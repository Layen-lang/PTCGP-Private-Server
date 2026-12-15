//! Minimal protobuf wire codec, without schema: fields keep their wire
//! form so that messages can be renumbered and rebuilt.

use alloc::string::String;
use alloc::vec::Vec;

/// One field as found on the wire: `int` for varints (wire type 0), `data`
/// for the other wire types.
#[derive(Clone, Debug, PartialEq)]
pub struct Field {
    pub n: u32,
    pub wt: u8,
    pub int: u64,
    pub data: Vec<u8>,
}

impl Field {
    /// The same field under another number.
    pub fn renumbered(&self, n: u32) -> Field {
        Field { n, ..self.clone() }
    }
}

pub fn parse(buf: &[u8]) -> Result<Vec<Field>, String> {
    let mut out = Vec::new();
    let mut i = 0usize;
    while i < buf.len() {
        let key = varint(buf, &mut i)?;
        let n = (key >> 3) as u32;
        let wt = (key & 7) as u8;
        if n == 0 {
            return Err(String::from("field 0"));
        }
        match wt {
            0 => {
                let v = varint(buf, &mut i)?;
                out.push(Field { n, wt, int: v, data: Vec::new() });
            }
            1 | 5 => {
                let len = if wt == 1 { 8 } else { 4 };
                let end = i.checked_add(len).filter(|e| *e <= buf.len()).ok_or_else(|| String::from("truncated fixed"))?;
                out.push(Field { n, wt, int: 0, data: buf[i..end].to_vec() });
                i = end;
            }
            2 => {
                let len = varint(buf, &mut i)? as usize;
                let end = i.checked_add(len).filter(|e| *e <= buf.len()).ok_or_else(|| String::from("truncated bytes"))?;
                out.push(Field { n, wt, int: 0, data: buf[i..end].to_vec() });
                i = end;
            }
            _ => return Err(alloc::format!("wire type {}", wt)),
        }
    }
    Ok(out)
}

fn varint(buf: &[u8], i: &mut usize) -> Result<u64, String> {
    let mut result = 0u64;
    let mut shift = 0u32;
    loop {
        let b = *buf.get(*i).ok_or_else(|| String::from("truncated varint"))?;
        *i += 1;
        if shift < 64 {
            result |= ((b & 0x7f) as u64) << shift;
        }
        if b & 0x80 == 0 {
            return Ok(result);
        }
        shift += 7;
    }
}

fn push_varint(out: &mut Vec<u8>, mut value: u64) {
    loop {
        let b = (value & 0x7f) as u8;
        value >>= 7;
        if value == 0 {
            out.push(b);
            return;
        }
        out.push(b | 0x80);
    }
}

pub fn encode(fields: &[Field]) -> Vec<u8> {
    let mut out = Vec::new();
    for f in fields {
        push_varint(&mut out, ((f.n as u64) << 3) | f.wt as u64);
        match f.wt {
            0 => push_varint(&mut out, f.int),
            2 => {
                push_varint(&mut out, f.data.len() as u64);
                out.extend_from_slice(&f.data);
            }
            _ => out.extend_from_slice(&f.data),
        }
    }
    out
}

pub fn bytes(n: u32, data: Vec<u8>) -> Field {
    Field { n, wt: 2, int: 0, data }
}

pub fn msg(n: u32, fields: &[Field]) -> Field {
    bytes(n, encode(fields))
}

pub fn int(n: u32, value: u64) -> Field {
    Field { n, wt: 0, int: value, data: Vec::new() }
}

pub fn get(fields: &[Field], n: u32) -> Option<&Field> {
    fields.iter().find(|f| f.n == n)
}

pub fn all(fields: &[Field], n: u32) -> impl Iterator<Item = &Field> {
    fields.iter().filter(move |f| f.n == n)
}

/// The parsed sub-message of field `n` (empty when absent or invalid).
pub fn sub(fields: &[Field], n: u32) -> Vec<Field> {
    get(fields, n).and_then(|f| parse(&f.data).ok()).unwrap_or_default()
}

/// The varint of field `n`, or 0.
pub fn num(fields: &[Field], n: u32) -> u64 {
    get(fields, n).map(|f| f.int).unwrap_or(0)
}

/// The string of field `n`, or "".
pub fn text(fields: &[Field], n: u32) -> String {
    get(fields, n).map(|f| String::from_utf8_lossy(&f.data).into_owned()).unwrap_or_default()
}

/// Values of a repeated varint field, packed or not.
pub fn varints(fields: &[Field], n: u32) -> Vec<u64> {
    let mut out = Vec::new();
    for f in all(fields, n) {
        if f.wt == 0 {
            out.push(f.int);
        } else if f.wt == 2 {
            let mut i = 0;
            while i < f.data.len() {
                match varint(&f.data, &mut i) {
                    Ok(v) => out.push(v),
                    Err(_) => break,
                }
            }
        }
    }
    out
}
