//! MasterMemory containers: a MessagePack map `table → [offset, length]`
//! (fixed int32 values) followed by one chunk per table, usually an LZ4
//! extension (type 99). Only the edited tables are rebuilt; every other chunk
//! is copied byte for byte and the header is patched in place.
use anyhow::{bail, ensure, Context, Result};

pub struct Master {
    data: Vec<u8>,
    body: usize,
    tables: Vec<Table>,
}

struct Table {
    name: String,
    slot: usize,
    offset: usize,
    length: usize,
}

fn be(d: &[u8], p: usize, n: usize) -> Result<u64> {
    let b = d.get(p..p + n).context("truncated MessagePack")?;
    Ok(b.iter().fold(0u64, |a, x| (a << 8) | *x as u64))
}

/// Length of the MessagePack value at `p`.
fn skip(d: &[u8], p: usize) -> Result<usize> {
    let m = *d.get(p).context("truncated MessagePack")?;
    let (head, body, items) = match m {
        0x00..=0x7f | 0xe0..=0xff | 0xc0 | 0xc2 | 0xc3 => (1, 0, 0),
        0x80..=0x8f => (1, 0, 2 * (m & 0x0f) as usize),
        0x90..=0x9f => (1, 0, (m & 0x0f) as usize),
        0xa0..=0xbf => (1, (m & 0x1f) as usize, 0),
        0xcc | 0xd0 => (2, 0, 0),
        0xcd | 0xd1 => (3, 0, 0),
        0xce | 0xd2 | 0xca => (5, 0, 0),
        0xcf | 0xd3 | 0xcb => (9, 0, 0),
        0xd9 | 0xc4 => (2, be(d, p + 1, 1)? as usize, 0),
        0xda | 0xc5 => (3, be(d, p + 1, 2)? as usize, 0),
        0xdb | 0xc6 => (5, be(d, p + 1, 4)? as usize, 0),
        0xd4 => (3, 0, 0),
        0xd5 => (4, 0, 0),
        0xd6 => (6, 0, 0),
        0xd7 => (10, 0, 0),
        0xd8 => (18, 0, 0),
        0xc7 => (3, be(d, p + 1, 1)? as usize, 0),
        0xc8 => (4, be(d, p + 1, 2)? as usize, 0),
        0xc9 => (6, be(d, p + 1, 4)? as usize, 0),
        0xdc => (3, 0, be(d, p + 1, 2)? as usize),
        0xdd => (5, 0, be(d, p + 1, 4)? as usize),
        0xde => (3, 0, 2 * be(d, p + 1, 2)? as usize),
        0xdf => (5, 0, 2 * be(d, p + 1, 4)? as usize),
        0xc1 => bail!("invalid MessagePack marker"),
    };
    let mut end = p + head + body;
    for _ in 0..items {
        end += skip(d, end)?;
    }
    ensure!(end <= d.len(), "truncated MessagePack");
    Ok(end - p)
}

/// `(count, first item)` of a map or array at `p`.
fn container(d: &[u8], p: usize) -> Result<(usize, usize)> {
    let m = *d.get(p).context("truncated MessagePack")?;
    Ok(match m {
        0x80..=0x8f | 0x90..=0x9f => ((m & 0x0f) as usize, p + 1),
        0xdc | 0xde => (be(d, p + 1, 2)? as usize, p + 3),
        0xdd | 0xdf => (be(d, p + 1, 4)? as usize, p + 5),
        _ => bail!("MessagePack map or array expected"),
    })
}

fn str_at(d: &[u8], p: usize) -> Result<Option<&str>> {
    let m = d[p];
    let (head, n) = match m {
        0xa0..=0xbf => (1, (m & 0x1f) as usize),
        0xd9 => (2, be(d, p + 1, 1)? as usize),
        0xda => (3, be(d, p + 1, 2)? as usize),
        0xdb => (5, be(d, p + 1, 4)? as usize),
        _ => return Ok(None),
    };
    Ok(Some(std::str::from_utf8(d.get(p + head..p + head + n).context("truncated string")?)?))
}

/// `(value, encoded width)` of an integer at `p`.
fn int_at(d: &[u8], p: usize) -> Result<Option<(i64, usize)>> {
    let m = d[p];
    Ok(Some(match m {
        0x00..=0x7f => (m as i64, 1),
        0xe0..=0xff => (m as i8 as i64, 1),
        0xcc => (be(d, p + 1, 1)? as i64, 2),
        0xcd => (be(d, p + 1, 2)? as i64, 3),
        0xce => (be(d, p + 1, 4)? as i64, 5),
        0xcf => (be(d, p + 1, 8)? as i64, 9),
        0xd0 => (be(d, p + 1, 1)? as u8 as i8 as i64, 2),
        0xd1 => (be(d, p + 1, 2)? as u16 as i16 as i64, 3),
        0xd2 => (be(d, p + 1, 4)? as u32 as i32 as i64, 5),
        0xd3 => (be(d, p + 1, 8)? as i64, 9),
        _ => return Ok(None),
    }))
}

/// Writes `v` over the integer at `p`, keeping its encoded width.
fn put_int(d: &mut [u8], p: usize, v: i64) -> Result<()> {
    let m = d[p];
    match m {
        0x00..=0x7f | 0xe0..=0xff => {
            ensure!((-32..=127).contains(&v), "value {v} does not fit the stored integer");
            d[p] = v as i8 as u8;
        }
        0xcc | 0xd0 => {
            ensure!(if m == 0xcc { (0..=255).contains(&v) } else { (-128..=127).contains(&v) }, "value {v} does not fit");
            d[p + 1] = v as u8;
        }
        0xcd | 0xd1 => {
            ensure!(if m == 0xcd { (0..=0xffff).contains(&v) } else { (-32768..=32767).contains(&v) }, "value {v} does not fit");
            d[p + 1..p + 3].copy_from_slice(&(v as u16).to_be_bytes());
        }
        0xce | 0xd2 => {
            ensure!(if m == 0xce { (0..=u32::MAX as i64).contains(&v) } else { i32::try_from(v).is_ok() }, "value {v} does not fit");
            d[p + 1..p + 5].copy_from_slice(&(v as u32).to_be_bytes());
        }
        0xcf | 0xd3 => d[p + 1..p + 9].copy_from_slice(&v.to_be_bytes()),
        _ => bail!("integer expected"),
    }
    Ok(())
}

/// Sets `field` in every row (map) of a table (array of maps) for which
/// `f(old)` returns a new value; returns the number of changed rows.
pub fn set_int_field(table: &mut [u8], field: &str, f: impl Fn(i64) -> Option<i64>) -> Result<usize> {
    let (rows, mut p) = container(table, 0)?;
    let mut changed = 0;
    let mut seen = 0;
    for _ in 0..rows {
        let (entries, mut q) = container(table, p)?;
        for _ in 0..entries {
            let key = str_at(table, q)?;
            let value = q + skip(table, q)?;
            if key == Some(field) {
                seen += 1;
                let (old, _) = int_at(table, value)?.with_context(|| format!("{field} is not an integer"))?;
                if let Some(new) = f(old) {
                    if new != old {
                        put_int(table, value, new)?;
                        changed += 1;
                    }
                }
            }
            q = value + skip(table, value)?;
        }
        p = q;
    }
    ensure!(seen > 0, "field {field} not found");
    Ok(changed)
}

impl Master {
    pub fn parse(data: Vec<u8>) -> Result<Self> {
        let (count, mut p) = container(&data, 0)?;
        ensure!(matches!(data[0], 0x80..=0x8f | 0xde | 0xdf), "MasterMemory header is not a map");
        let mut tables = Vec::with_capacity(count);
        for _ in 0..count {
            let name = str_at(&data, p)?.context("table name")?.to_owned();
            p += skip(&data, p)?;
            ensure!(
                data.get(p) == Some(&0x92) && data.get(p + 1) == Some(&0xd2) && data.get(p + 6) == Some(&0xd2),
                "{name}: header range is not [int32, int32]"
            );
            let offset = be(&data, p + 2, 4)? as usize;
            let length = be(&data, p + 7, 4)? as usize;
            tables.push(Table { name, slot: p, offset, length });
            p += 11;
        }
        let body = p;
        for t in &tables {
            ensure!(body + t.offset + t.length <= data.len(), "{}: range exceeds the file", t.name);
        }
        Ok(Self { data, body, tables })
    }

    fn find(&self, name: &str) -> Result<&Table> {
        self.tables.iter().find(|t| t.name == name).with_context(|| format!("table {name} missing"))
    }

    /// The MessagePack rows of a table.
    pub fn table(&self, name: &str) -> Result<Vec<u8>> {
        let t = self.find(name)?;
        let chunk = &self.data[self.body + t.offset..self.body + t.offset + t.length];
        match ext(chunk)? {
            Some((99, payload)) => {
                let (size, w) = int_at(payload, 0)?.context("LZ4 size")?;
                Ok(lz4_flex::block::decompress(&payload[w..], size as usize)?)
            }
            Some((k, _)) => bail!("{name}: unsupported chunk extension {k}"),
            None => Ok(chunk.to_vec()),
        }
    }

    /// Replaces the rows of a table (stored LZ4-compressed).
    pub fn set_table(&mut self, name: &str, rows: &[u8]) -> Result<()> {
        let i = self.tables.iter().position(|t| t.name == name).with_context(|| format!("table {name} missing"))?;
        let mut payload = vec![0xd2];
        payload.extend((rows.len() as u32).to_be_bytes());
        payload.extend(lz4_flex::block::compress(rows));
        let n = payload.len();
        let mut chunk = match n {
            0..=0xff => vec![0xc7, n as u8],
            0x100..=0xffff => {
                let mut v = vec![0xc8];
                v.extend((n as u16).to_be_bytes());
                v
            }
            _ => {
                let mut v = vec![0xc9];
                v.extend((n as u32).to_be_bytes());
                v
            }
        };
        chunk.push(99);
        chunk.extend(payload);
        let (offset, length) = (self.tables[i].offset, self.tables[i].length);
        let start = self.body + offset;
        self.data.splice(start..start + length, chunk.iter().copied());
        let delta = chunk.len() as i64 - length as i64;
        for t in &mut self.tables {
            if t.offset > offset {
                t.offset = (t.offset as i64 + delta) as usize;
            }
        }
        self.tables[i].length = chunk.len();
        for t in &self.tables {
            self.data[t.slot + 2..t.slot + 6].copy_from_slice(&(t.offset as u32).to_be_bytes());
            self.data[t.slot + 7..t.slot + 11].copy_from_slice(&(t.length as u32).to_be_bytes());
        }
        Ok(())
    }

    pub fn bytes(&self) -> &[u8] {
        &self.data
    }
}

fn ext(d: &[u8]) -> Result<Option<(i8, &[u8])>> {
    let (n, kind) = match d.first() {
        Some(0xc7) => (be(d, 1, 1)? as usize, 2),
        Some(0xc8) => (be(d, 1, 2)? as usize, 3),
        Some(0xc9) => (be(d, 1, 4)? as usize, 5),
        _ => return Ok(None),
    };
    ensure!(kind + 1 + n == d.len(), "chunk extension length");
    Ok(Some((d[kind] as i8, &d[kind + 1..])))
}

#[cfg(test)]
mod tests {
    use super::*;

    fn sample() -> Vec<u8> {
        // {"A": [0, n], "B": [n, m]} then two plain chunks.
        let a = [0x91, 0x81, 0xa1, b'x', 0x05];
        let b = [0x92, 0x81, 0xa1, b'x', 0x02, 0x81, 0xa1, b'x', 0x07];
        let mut d = vec![0x82];
        for (name, off, len) in [("A", 0u32, a.len() as u32), ("B", a.len() as u32, b.len() as u32)] {
            d.extend([0xa1, name.as_bytes()[0], 0x92, 0xd2]);
            d.extend(off.to_be_bytes());
            d.push(0xd2);
            d.extend(len.to_be_bytes());
        }
        d.extend(a);
        d.extend(b);
        d
    }

    #[test]
    fn edits_one_table_and_keeps_the_others() {
        let mut m = Master::parse(sample()).unwrap();
        let mut rows = m.table("A").unwrap();
        assert_eq!(set_int_field(&mut rows, "x", |v| (v > 0).then_some(0)).unwrap(), 1);
        m.set_table("A", &rows).unwrap();
        let again = Master::parse(m.bytes().to_vec()).unwrap();
        assert_eq!(again.table("A").unwrap(), [0x91, 0x81, 0xa1, b'x', 0x00]);
        assert_eq!(again.table("B").unwrap(), [0x92, 0x81, 0xa1, b'x', 0x02, 0x81, 0xa1, b'x', 0x07]);
    }
}
