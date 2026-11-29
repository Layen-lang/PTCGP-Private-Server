//! Frames exchanged with the local server's engine link.
//!
//! Every frame is `u32 length (LE) | u8 kind | payload`, where `length`
//! counts the kind byte and the payload. Integers are little endian, byte
//! strings and text are `u32 length | bytes`, and lists are `u32 count |
//! items`. The Go side lives in internal/battle/enginelink.

use alloc::string::String;
use alloc::vec::Vec;

pub const PROTOCOL_VERSION: u32 = 1;

// Server to engine host.
pub const CREATE: u8 = 1;
pub const ACTION: u8 = 2;
pub const CLOSE: u8 = 3;
pub const PING: u8 = 4;

// Engine host to server.
pub const HELLO: u8 = 10;
pub const CREATED: u8 = 11;
pub const INITIAL: u8 = 12;
pub const PROGRESS: u8 = 13;
pub const ACTION_RESULT: u8 = 14;
pub const FINISHED: u8 = 15;
pub const PONG: u8 = 17;

pub struct Writer {
    pub bytes: Vec<u8>,
}

impl Writer {
    pub fn frame(kind: u8) -> Writer {
        let mut bytes = Vec::with_capacity(256);
        bytes.extend_from_slice(&[0, 0, 0, 0, kind]);
        Writer { bytes }
    }

    pub fn u8(&mut self, value: u8) -> &mut Self {
        self.bytes.push(value);
        self
    }

    pub fn u32(&mut self, value: u32) -> &mut Self {
        self.bytes.extend_from_slice(&value.to_le_bytes());
        self
    }

    pub fn i32(&mut self, value: i32) -> &mut Self {
        self.bytes.extend_from_slice(&value.to_le_bytes());
        self
    }

    pub fn i64(&mut self, value: i64) -> &mut Self {
        self.bytes.extend_from_slice(&value.to_le_bytes());
        self
    }

    pub fn bytes(&mut self, value: &[u8]) -> &mut Self {
        self.u32(value.len() as u32);
        self.bytes.extend_from_slice(value);
        self
    }

    pub fn str(&mut self, value: &str) -> &mut Self {
        self.bytes(value.as_bytes())
    }

    pub fn list(&mut self, values: &[Vec<u8>]) -> &mut Self {
        self.u32(values.len() as u32);
        for value in values {
            self.bytes(value);
        }
        self
    }

    pub fn finish(mut self) -> Vec<u8> {
        let length = (self.bytes.len() - 4) as u32;
        self.bytes[..4].copy_from_slice(&length.to_le_bytes());
        self.bytes
    }
}

pub struct Reader<'a> {
    data: &'a [u8],
    position: usize,
}

impl<'a> Reader<'a> {
    pub fn new(data: &'a [u8]) -> Reader<'a> {
        Reader { data, position: 0 }
    }

    fn take(&mut self, count: usize) -> Option<&'a [u8]> {
        let end = self.position.checked_add(count)?;
        let slice = self.data.get(self.position..end)?;
        self.position = end;
        Some(slice)
    }

    pub fn u8(&mut self) -> Option<u8> {
        Some(self.take(1)?[0])
    }

    pub fn u32(&mut self) -> Option<u32> {
        Some(u32::from_le_bytes(self.take(4)?.try_into().ok()?))
    }

    pub fn i32(&mut self) -> Option<i32> {
        Some(i32::from_le_bytes(self.take(4)?.try_into().ok()?))
    }

    pub fn u64(&mut self) -> Option<u64> {
        Some(u64::from_le_bytes(self.take(8)?.try_into().ok()?))
    }

    pub fn bytes(&mut self) -> Option<&'a [u8]> {
        let length = self.u32()? as usize;
        self.take(length)
    }

    pub fn str(&mut self) -> Option<String> {
        Some(String::from(core::str::from_utf8(self.bytes()?).ok()?))
    }

    pub fn list(&mut self) -> Option<Vec<&'a [u8]>> {
        let count = self.u32()? as usize;
        if count > 4096 {
            return None;
        }
        let mut items = Vec::with_capacity(count);
        for _ in 0..count {
            items.push(self.bytes()?);
        }
        Some(items)
    }
}
