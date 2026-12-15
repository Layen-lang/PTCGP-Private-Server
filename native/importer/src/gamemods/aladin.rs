//! Aladin (ALI2) indexes: one 48-byte row per asset name (content hash,
//! plain size, blob hash, blob size, key, flags). A modified asset gets a new
//! row and a new blob named after the hash of its encrypted bytes, so the
//! game accepts it and the original files stay untouched.
use anyhow::{ensure, Context, Result};
use std::collections::HashMap;

pub fn hash(data: &[u8]) -> u64 {
    xxhash_rust::xxh64::xxh64(data, 0)
}
pub fn hex(v: u64) -> String {
    format!("{v:016x}")
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct Row {
    pub content: u64,
    pub plain_size: u64,
    pub blob: u64,
    pub blob_size: u64,
    pub key: u64,
    pub flags: u64,
}

pub struct Index {
    data: Vec<u8>,
    rows: HashMap<String, usize>,
}

fn le16(d: &[u8], p: usize) -> Result<usize> {
    Ok(u16::from_le_bytes(d.get(p..p + 2).context("truncated index")?.try_into()?) as usize)
}
fn le32(d: &[u8], p: usize) -> Result<usize> {
    Ok(u32::from_le_bytes(d.get(p..p + 4).context("truncated index")?.try_into()?) as usize)
}
fn le64(d: &[u8], p: usize) -> Result<u64> {
    Ok(u64::from_le_bytes(d.get(p..p + 8).context("truncated index")?.try_into()?))
}

impl Index {
    pub fn parse(data: Vec<u8>) -> Result<Self> {
        ensure!(data.get(4..8) == Some(b"ALI2"), "not an ALI2 index");
        let root = le32(&data, 0)?;
        let delta = le32(&data, root)? as i32;
        let vt = (root as isize - delta as isize) as usize;
        let vector = |field: usize| -> Result<usize> {
            let p = root + le16(&data, vt + 4 + field * 2)?;
            Ok(p + le32(&data, p)?)
        };
        let rows = vector(0)?;
        let names = vector(2)?;
        let n = le32(&data, rows)?;
        ensure!(n == le32(&data, names)?, "index counts differ");
        ensure!(rows + 4 + n * 48 <= data.len(), "index rows truncated");
        let mut out = HashMap::with_capacity(n);
        for i in 0..n {
            let p = names + 4 + i * 4;
            let p = p + le32(&data, p)?;
            let len = le32(&data, p)?;
            let name = std::str::from_utf8(data.get(p + 4..p + 4 + len).context("index string")?)?;
            out.insert(name.to_owned(), rows + 4 + i * 48);
        }
        Ok(Self { data, rows: out })
    }
    pub fn row(&self, name: &str) -> Result<Row> {
        let p = *self.rows.get(name).with_context(|| format!("{name} missing from the index"))?;
        let f = |i: usize| le64(&self.data, p + i * 8);
        Ok(Row { content: f(0)?, plain_size: f(1)?, blob: f(2)?, blob_size: f(3)?, key: f(4)?, flags: f(5)? })
    }
    pub fn set_row(&mut self, name: &str, row: Row) -> Result<()> {
        let p = *self.rows.get(name).with_context(|| format!("{name} missing from the index"))?;
        for (i, v) in [row.content, row.plain_size, row.blob, row.blob_size, row.key, row.flags].into_iter().enumerate() {
            self.data[p + i * 8..p + i * 8 + 8].copy_from_slice(&v.to_le_bytes());
        }
        Ok(())
    }
    pub fn bytes(&self) -> &[u8] {
        &self.data
    }
    pub fn names(&self) -> impl Iterator<Item = &str> {
        self.rows.keys().map(String::as_str)
    }
}

/// Device path of a blob or index, relative to the game's files folder.
/// `namespace` is `Default` (assets) or `aladin` (master data).
pub fn blob_path(namespace: &str, blob: u64) -> String {
    let h = hex(blob);
    format!("Sharin.Resources/{namespace}/blob/{}/{h}.aladin", &h[..2])
}
pub fn index_path(namespace: &str, index: u64) -> String {
    let h = hex(index);
    format!("Sharin.Resources/{namespace}/index/{}/{h}.aladin", &h[..2])
}

/// Encrypts `plain` as the new content of `row`; returns the new row and the
/// blob bytes.
pub fn seal(key: Option<&[u8; 32]>, row: Row, plain: &[u8]) -> (Row, Vec<u8>) {
    let content = hash(plain);
    let blob = if row.key == 0 { plain.to_vec() } else { crate::crypto::cipher_blob(key, content, plain) };
    let new = Row { content, plain_size: plain.len() as u64, blob: hash(&blob), blob_size: blob.len() as u64, ..row };
    (new, blob)
}

/// Decrypts a blob of `row`, checking its name and size.
pub fn open(key: Option<&[u8; 32]>, row: Row, blob: &[u8]) -> Result<Vec<u8>> {
    ensure!(blob.len() as u64 == row.blob_size, "blob size differs from the index");
    ensure!(hash(blob) == row.blob, "blob hash differs from the index");
    let plain = if row.key == 0 { blob.to_vec() } else { crate::crypto::cipher_blob(key, row.content, blob) };
    ensure!(hash(&plain) == row.content, "blob content differs from the index");
    Ok(plain)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn seal_open_roundtrip() {
        let key = [7u8; 32];
        let row = Row { content: 0, plain_size: 0, blob: 0, blob_size: 0, key: 1, flags: 3 };
        let (row, blob) = seal(Some(&key), row, b"bundle bytes");
        assert_eq!(row.flags, 3);
        assert_ne!(blob, b"bundle bytes");
        assert_eq!(open(Some(&key), row, &blob).unwrap(), b"bundle bytes");
        let (row, blob) = seal(None, row, b"master bytes");
        assert_eq!(open(None, row, &blob).unwrap(), b"master bytes");
    }
}
