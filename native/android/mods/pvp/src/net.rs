//! Non-blocking TCP client polled once per frame from the game's main thread.

use alloc::vec::Vec;
use core::ffi::c_void;

use crate::sys;

/// Device-side port of the engine link. The local server maps it to its own
/// listener with `adb reverse tcp:47023 tcp:<port>`.
pub const ENGINE_PORT: u16 = 47023;
const RETRY_MS: i64 = 2000;
const MAX_FRAME: usize = 16 * 1024 * 1024;

#[derive(PartialEq, Eq, Clone, Copy)]
enum State {
    Idle,
    Connecting,
    Connected,
}

pub struct Connection {
    fd: i32,
    state: State,
    last_attempt: i64,
    input: Vec<u8>,
    output: Vec<u8>,
}

pub enum Event {
    Connected,
    Disconnected,
}

impl Connection {
    pub fn new() -> Connection {
        Connection { fd: -1, state: State::Idle, last_attempt: i64::MIN / 2, input: Vec::new(), output: Vec::new() }
    }

    pub fn is_connected(&self) -> bool {
        self.state == State::Connected
    }

    pub fn send(&mut self, frame: Vec<u8>) {
        if self.state == State::Connected {
            self.output.extend_from_slice(&frame);
        }
    }

    /// Advances the connection and returns complete frames (kind + payload).
    pub fn poll(&mut self, events: &mut Vec<Event>) -> Vec<Vec<u8>> {
        let mut frames = Vec::new();
        match self.state {
            State::Idle => self.try_connect(),
            State::Connecting => self.finish_connect(events),
            State::Connected => {
                self.read(events);
                while let Some(frame) = self.next_frame(events) {
                    frames.push(frame);
                }
                self.flush(events);
            }
        }
        frames
    }

    /// Sends queued frames without reading, for frames produced this tick.
    pub fn flush_pending(&mut self) {
        let mut ignored = Vec::new();
        self.flush(&mut ignored);
    }

    fn try_connect(&mut self) {
        let now = sys::now_ms();
        if now - self.last_attempt < RETRY_MS {
            return;
        }
        self.last_attempt = now;
        unsafe {
            let fd = sys::socket(sys::AF_INET, sys::SOCK_STREAM | sys::SOCK_NONBLOCK | sys::SOCK_CLOEXEC, 0);
            if fd < 0 {
                return;
            }
            let address = sys::SockAddrIn { family: sys::AF_INET as u16, port: ENGINE_PORT.to_be(), addr: u32::from_be_bytes([127, 0, 0, 1]).to_be(), zero: [0; 8] };
            let result = sys::connect(fd, &address, core::mem::size_of::<sys::SockAddrIn>() as u32);
            if result == 0 || sys::errno() == sys::EINPROGRESS {
                self.fd = fd;
                self.state = State::Connecting;
            } else {
                sys::close(fd);
            }
        }
    }

    fn finish_connect(&mut self, events: &mut Vec<Event>) {
        let mut descriptor = sys::PollFd { fd: self.fd, events: sys::POLLOUT, revents: 0 };
        unsafe {
            if sys::poll(&mut descriptor, 1, 0) <= 0 {
                if sys::now_ms() - self.last_attempt > 5000 {
                    self.reset(events, false);
                }
                return;
            }
            let mut error: i32 = 0;
            let mut length = 4u32;
            sys::getsockopt(self.fd, sys::SOL_SOCKET, sys::SO_ERROR, &mut error as *mut i32 as *mut c_void, &mut length);
            if error != 0 || descriptor.revents & (sys::POLLERR | sys::POLLHUP) != 0 {
                self.reset(events, false);
                return;
            }
            let enabled: i32 = 1;
            sys::setsockopt(self.fd, sys::IPPROTO_TCP, sys::TCP_NODELAY, &enabled as *const i32 as *const c_void, 4);
        }
        self.state = State::Connected;
        self.input.clear();
        self.output.clear();
        events.push(Event::Connected);
    }

    fn read(&mut self, events: &mut Vec<Event>) {
        let mut buffer = [0u8; 16384];
        loop {
            let count = unsafe { sys::recv(self.fd, buffer.as_mut_ptr() as *mut c_void, buffer.len(), 0) };
            if count > 0 {
                self.input.extend_from_slice(&buffer[..count as usize]);
                continue;
            }
            if count == 0 || sys::errno() != sys::EAGAIN {
                self.reset(events, true);
            }
            return;
        }
    }

    fn next_frame(&mut self, events: &mut Vec<Event>) -> Option<Vec<u8>> {
        if self.input.len() < 4 {
            return None;
        }
        let length = u32::from_le_bytes([self.input[0], self.input[1], self.input[2], self.input[3]]) as usize;
        if length == 0 || length > MAX_FRAME {
            self.reset(events, true);
            return None;
        }
        if self.input.len() < 4 + length {
            return None;
        }
        let frame = self.input[4..4 + length].to_vec();
        self.input.drain(..4 + length);
        Some(frame)
    }

    fn flush(&mut self, events: &mut Vec<Event>) {
        while self.state == State::Connected && !self.output.is_empty() {
            let count = unsafe { sys::send(self.fd, self.output.as_ptr() as *const c_void, self.output.len(), sys::MSG_NOSIGNAL) };
            if count > 0 {
                self.output.drain(..count as usize);
                continue;
            }
            if sys::errno() != sys::EAGAIN {
                self.reset(events, true);
            }
            return;
        }
    }

    fn reset(&mut self, events: &mut Vec<Event>, was_connected: bool) {
        if self.fd >= 0 {
            unsafe { sys::close(self.fd) };
        }
        self.fd = -1;
        self.state = State::Idle;
        self.input.clear();
        self.output.clear();
        if was_connected {
            events.push(Event::Disconnected);
        }
    }
}
