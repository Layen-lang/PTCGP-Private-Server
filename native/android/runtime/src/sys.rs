//! Minimal bionic bindings. The modules are linked against generated stub
//! libraries (see ../build.ps1), so every symbol here is resolved at load
//! time from the device's own libc, libdl and liblog.

use core::ffi::{c_char, c_int, c_void};

pub const RTLD_NOW: c_int = 2;
pub const RTLD_NOLOAD: c_int = 4;

pub const AF_INET: c_int = 2;
pub const SOCK_STREAM: c_int = 1;
pub const SOCK_NONBLOCK: c_int = 0o4000;
pub const SOCK_CLOEXEC: c_int = 0o2000000;
pub const IPPROTO_TCP: c_int = 6;
pub const TCP_NODELAY: c_int = 1;
pub const SOL_SOCKET: c_int = 1;
pub const SO_ERROR: c_int = 4;
pub const POLLIN: i16 = 0x1;
pub const POLLOUT: i16 = 0x4;
pub const POLLERR: i16 = 0x8;
pub const POLLHUP: i16 = 0x10;
pub const EAGAIN: c_int = 11;
pub const EINPROGRESS: c_int = 115;
pub const MSG_NOSIGNAL: c_int = 0x4000;
pub const PROT_READ: c_int = 1;
pub const PROT_WRITE: c_int = 2;
pub const PROT_EXEC: c_int = 4;
pub const MAP_PRIVATE: c_int = 2;
pub const MAP_ANONYMOUS: c_int = 0x20;
pub const ANDROID_LOG_INFO: c_int = 4;
pub const ANDROID_LOG_WARN: c_int = 5;
pub const ANDROID_LOG_ERROR: c_int = 6;

#[repr(C)]
pub struct SockAddrIn {
    pub family: u16,
    pub port: u16,
    pub addr: u32,
    pub zero: [u8; 8],
}

#[repr(C)]
pub struct PollFd {
    pub fd: c_int,
    pub events: i16,
    pub revents: i16,
}

#[repr(C)]
pub struct DlInfo {
    pub fname: *const c_char,
    pub fbase: *mut c_void,
    pub sname: *const c_char,
    pub saddr: *mut c_void,
}

/// Bionic's `struct dirent` on 64-bit targets.
#[repr(C)]
pub struct Dirent {
    pub ino: u64,
    pub off: i64,
    pub reclen: u16,
    pub kind: u8,
    pub name: [c_char; 256],
}

#[repr(C)]
pub struct TimeSpec {
    pub sec: i64,
    pub nsec: i64,
}

extern "C" {
    pub fn malloc(size: usize) -> *mut c_void;
    pub fn free(ptr: *mut c_void);
    pub fn realloc(ptr: *mut c_void, size: usize) -> *mut c_void;
    pub fn posix_memalign(out: *mut *mut c_void, align: usize, size: usize) -> c_int;
    pub fn abort() -> !;
    pub fn usleep(us: u32) -> c_int;
    pub fn pthread_create(thread: *mut usize, attr: *const c_void, start: extern "C" fn(*mut c_void) -> *mut c_void, arg: *mut c_void) -> c_int;
    pub fn pthread_detach(thread: usize) -> c_int;
    pub fn dlopen(name: *const c_char, flags: c_int) -> *mut c_void;
    pub fn dlsym(handle: *mut c_void, name: *const c_char) -> *mut c_void;
    pub fn socket(domain: c_int, kind: c_int, protocol: c_int) -> c_int;
    pub fn connect(fd: c_int, addr: *const SockAddrIn, len: u32) -> c_int;
    pub fn send(fd: c_int, buf: *const c_void, len: usize, flags: c_int) -> isize;
    pub fn recv(fd: c_int, buf: *mut c_void, len: usize, flags: c_int) -> isize;
    pub fn close(fd: c_int) -> c_int;
    pub fn poll(fds: *mut PollFd, count: u64, timeout: c_int) -> c_int;
    pub fn setsockopt(fd: c_int, level: c_int, name: c_int, value: *const c_void, len: u32) -> c_int;
    pub fn getsockopt(fd: c_int, level: c_int, name: c_int, value: *mut c_void, len: *mut u32) -> c_int;
    pub fn clock_gettime(clock: c_int, ts: *mut TimeSpec) -> c_int;
    pub fn __errno() -> *mut c_int;
    pub fn mmap(addr: *mut c_void, length: usize, prot: c_int, flags: c_int, fd: c_int, offset: i64) -> *mut c_void;
    pub fn mprotect(addr: *mut c_void, length: usize, prot: c_int) -> c_int;
    pub fn __android_log_write(priority: c_int, tag: *const c_char, text: *const c_char) -> c_int;
    pub fn dladdr(addr: *const c_void, info: *mut DlInfo) -> c_int;
    pub fn dlerror() -> *const c_char;
    pub fn opendir(path: *const c_char) -> *mut c_void;
    pub fn readdir(dir: *mut c_void) -> *const Dirent;
    pub fn closedir(dir: *mut c_void) -> c_int;
    fn __system_property_get(name: *const c_char, value: *mut c_char) -> c_int;
}

/// Bionic's PROP_VALUE_MAX.
const PROPERTY_SIZE: usize = 92;

/// The value of an Android system property, empty when it is not set; `name`
/// ends with a NUL byte.
pub fn property(name: &'static [u8]) -> alloc::string::String {
    if name.last() != Some(&0) {
        return alloc::string::String::new();
    }
    let mut value = [0u8; PROPERTY_SIZE];
    let length = unsafe { __system_property_get(name.as_ptr() as *const c_char, value.as_mut_ptr() as *mut c_char) };
    let length = (length.max(0) as usize).min(PROPERTY_SIZE);
    alloc::string::String::from(core::str::from_utf8(&value[..length]).unwrap_or(""))
}

pub fn errno() -> c_int {
    unsafe { *__errno() }
}

/// Monotonic milliseconds.
pub fn now_ms() -> i64 {
    let mut ts = TimeSpec { sec: 0, nsec: 0 };
    unsafe { clock_gettime(1, &mut ts) };
    ts.sec * 1000 + ts.nsec / 1_000_000
}

static mut LOG_TAG: *const u8 = b"Ptcgp\0".as_ptr();

/// Sets the tag of the module's lines in the Android log; `tag` ends with a
/// NUL byte. Called once, when the module loads.
pub fn set_log_tag(tag: &'static [u8]) {
    if tag.last() == Some(&0) {
        unsafe { *core::ptr::addr_of_mut!(LOG_TAG) = tag.as_ptr() };
    }
}

pub fn log(priority: c_int, text: &str) {
    let mut buffer = alloc::vec::Vec::with_capacity(text.len() + 1);
    buffer.extend_from_slice(text.as_bytes());
    buffer.push(0);
    unsafe { __android_log_write(priority, *core::ptr::addr_of!(LOG_TAG) as *const c_char, buffer.as_ptr() as *const c_char) };
}

#[macro_export]
macro_rules! info {
    ($($arg:tt)*) => { $crate::sys::log($crate::sys::ANDROID_LOG_INFO, &$crate::alloc::format!($($arg)*)) };
}

#[macro_export]
macro_rules! warn {
    ($($arg:tt)*) => { $crate::sys::log($crate::sys::ANDROID_LOG_WARN, &$crate::alloc::format!($($arg)*)) };
}

#[macro_export]
macro_rules! error {
    ($($arg:tt)*) => { $crate::sys::log($crate::sys::ANDROID_LOG_ERROR, &$crate::alloc::format!($($arg)*)) };
}

pub struct Malloc;

unsafe impl core::alloc::GlobalAlloc for Malloc {
    unsafe fn alloc(&self, layout: core::alloc::Layout) -> *mut u8 {
        if layout.align() <= 16 {
            malloc(layout.size()) as *mut u8
        } else {
            let mut out = core::ptr::null_mut();
            if posix_memalign(&mut out, layout.align(), layout.size()) != 0 {
                return core::ptr::null_mut();
            }
            out as *mut u8
        }
    }

    unsafe fn dealloc(&self, ptr: *mut u8, _: core::alloc::Layout) {
        free(ptr as *mut c_void)
    }

    unsafe fn realloc(&self, ptr: *mut u8, layout: core::alloc::Layout, size: usize) -> *mut u8 {
        if layout.align() <= 16 {
            realloc(ptr as *mut c_void, size) as *mut u8
        } else {
            let new = self.alloc(core::alloc::Layout::from_size_align_unchecked(size, layout.align()));
            if !new.is_null() {
                core::ptr::copy_nonoverlapping(ptr, new, core::cmp::min(layout.size(), size));
                self.dealloc(ptr, layout);
            }
            new
        }
    }
}
