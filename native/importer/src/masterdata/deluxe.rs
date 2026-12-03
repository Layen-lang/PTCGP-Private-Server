//! Guarded, same-size local override for the two retired Deluxe pack purchase windows.
//! All other tables, file offsets, encryption and the installed asset revision stay intact.
use super::{decode_chunk, decode_master, Parser};
use anyhow::{bail, ensure, Context, Result};
use serde_json::Value;

const TARGETS: [(&str, &str); 2] = [
    ("PC_PS_2509000_01", "SC_A4b_B1"),
    ("PC_PS_2609000_01", "SC_PACK_RELEASE_B4b_C1"),
];

pub fn patch_cipher(cipher: &[u8], content_hash: u64) -> Result<(Vec<u8>, usize)> {
    let plain = crate::crypto::decrypt_master(content_hash, cipher);
    let (patched, changed) = patch_memory(&plain)?;
    let cipher = crate::crypto::decrypt_master(content_hash, &patched);
    ensure!(cipher.len() == plain.len(), "Deluxe override changed the installed asset size");
    Ok((cipher, changed))
}

fn patch_memory(raw: &[u8]) -> Result<(Vec<u8>, usize)> {
    let mut parser = Parser::new(raw);
    let count = match parser.byte()? {
        b @ 0x80..=0x8f => (b & 15) as usize,
        0xde => u16::from_be_bytes(parser.take(2)?.try_into()?) as usize,
        0xdf => u32::from_be_bytes(parser.take(4)?.try_into()?) as usize,
        _ => bail!("MasterMemory header is not a map"),
    };
    ensure!(count <= 4096, "oversized MasterMemory header");
    let mut target = None;
    for _ in 0..count {
        let name = parser.value()?;
        ensure!(parser.byte()? == 0x92, "unexpected MasterMemory range encoding");
        let offset = parser.value()?.as_u64().context("invalid table offset")? as usize;
        let length_pos = parser.pos;
        let length = parser.value()?.as_u64().context("invalid table length")? as usize;
        if name.as_str() == Some("PackShopTop") {
            ensure!(target.is_none(), "duplicate PackShopTop table");
            target = Some((offset, length, length_pos, parser.pos));
        }
    }
    let body_start = parser.pos;
    let (offset, length, length_pos, length_end) = target.context("PackShopTop missing")?;
    let start = body_start.checked_add(offset).context("table offset overflow")?;
    let end = start.checked_add(length).context("table size overflow")?;
    let chunk = raw.get(start..end).context("PackShopTop outside asset")?;
    let mut table = decode_chunk(chunk)?;
    let rows = table.as_array_mut().context("PackShopTop is not an array")?;
    let mut changed = 0;
    for (id, old_schedule) in TARGETS {
        let matches: Vec<_> = rows.iter_mut()
            .filter(|row| row["PackShopTopID"].as_str() == Some(id)).collect();
        ensure!(matches.len() == 1, "expected exactly one Deluxe product {id}");
        let row = matches.into_iter().next().unwrap();
        let schedule = row["PurchaseScheduleID"].as_str().context("purchase schedule missing")?;
        ensure!(schedule == old_schedule || schedule == "SC_RELEASE",
            "unrecognized purchase schedule for {id}: {schedule}");
        if schedule != "SC_RELEASE" {
            row["PurchaseScheduleID"] = Value::String("SC_RELEASE".into());
            changed += 1;
        }
    }
    if changed == 0 { return Ok((raw.to_vec(), 0)); }
    // SC_RELEASE is the existing permanent purchase window used by Genetic Apex.
    let before = decode_master(raw)?;
    let schedules = before.tables.get("Schedule").and_then(Value::as_array)
        .context("Schedule table missing")?;
    ensure!(schedules.iter().any(|row| row["ScheduleID"] == "SC_RELEASE" && row["IsNoClose"] == true),
        "permanent release schedule unavailable");

    let mut encoded = Vec::new();
    encode(&table, &mut encoded)?;
    let compressed = lz4_flex::block::compress(&encoded);
    let mut payload = Vec::new();
    uint(encoded.len() as u64, &mut payload);
    payload.extend(compressed);
    let mut replacement = Vec::new();
    match payload.len() {
        n if n <= 255 => { replacement.extend([0xc7, n as u8, 99]); }
        n if n <= 65535 => { replacement.push(0xc8); replacement.extend((n as u16).to_be_bytes()); replacement.push(99); }
        n => { replacement.push(0xc9); replacement.extend((n as u32).to_be_bytes()); replacement.push(99); }
    }
    replacement.extend(payload);
    ensure!(replacement.len() <= length,
        "local purchase table does not fit its original asset range: {} > {length}", replacement.len());
    let mut result = raw.to_vec();
    rewrite_length(&mut result[length_pos..length_end], replacement.len() as u64)?;
    result[start..end].fill(0);
    result[start..start + replacement.len()].copy_from_slice(&replacement);

    let mut expected = before.tables;
    expected.insert("PackShopTop".into(), table);
    ensure!(decode_master(&result)?.tables == expected, "unrelated master data changed");
    ensure!(result.len() == raw.len(), "Deluxe override changed the installed asset size");
    Ok((result, changed))
}

fn rewrite_length(dst: &mut [u8], value: u64) -> Result<()> {
    match dst[0] {
        0x00..=0x7f if value <= 127 && dst.len() == 1 => dst[0] = value as u8,
        0xcc if value <= u8::MAX as u64 && dst.len() == 2 => dst[1] = value as u8,
        0xcd if value <= u16::MAX as u64 && dst.len() == 3 => dst[1..].copy_from_slice(&(value as u16).to_be_bytes()),
        0xce if value <= u32::MAX as u64 && dst.len() == 5 => dst[1..].copy_from_slice(&(value as u32).to_be_bytes()),
        0xcf if dst.len() == 9 => dst[1..].copy_from_slice(&value.to_be_bytes()),
        0xd1 if value <= i16::MAX as u64 && dst.len() == 3 => dst[1..].copy_from_slice(&(value as i16).to_be_bytes()),
        0xd2 if value <= i32::MAX as u64 && dst.len() == 5 => dst[1..].copy_from_slice(&(value as i32).to_be_bytes()),
        0xd3 if value <= i64::MAX as u64 && dst.len() == 9 => dst[1..].copy_from_slice(&(value as i64).to_be_bytes()),
        _ => bail!("cannot preserve MasterMemory range integer encoding"),
    }
    Ok(())
}

fn uint(n: u64, out: &mut Vec<u8>) {
    if n <= 127 { out.push(n as u8); }
    else if n <= 255 { out.extend([0xcc, n as u8]); }
    else if n <= 65535 { out.push(0xcd); out.extend((n as u16).to_be_bytes()); }
    else if n <= u32::MAX as u64 { out.push(0xce); out.extend((n as u32).to_be_bytes()); }
    else { out.push(0xcf); out.extend(n.to_be_bytes()); }
}
fn encode(v: &Value, out: &mut Vec<u8>) -> Result<()> {
    match v {
        Value::Null => out.push(0xc0),
        Value::Bool(b) => out.push(if *b { 0xc3 } else { 0xc2 }),
        Value::Number(n) => {
            if let Some(n) = n.as_u64() { uint(n, out); }
            else if let Some(n) = n.as_i64() { out.push(0xd3); out.extend(n.to_be_bytes()); }
            else { bail!("non-integer purchase field"); }
        }
        Value::String(s) => {
            let n = s.len();
            if n <= 31 { out.push(0xa0 | n as u8); }
            else if n <= 255 { out.extend([0xd9, n as u8]); }
            else if n <= 65535 { out.push(0xda); out.extend((n as u16).to_be_bytes()); }
            else { out.push(0xdb); out.extend((n as u32).to_be_bytes()); }
            out.extend(s.as_bytes());
        }
        Value::Array(items) => {
            let n = items.len();
            if n <= 15 { out.push(0x90 | n as u8); }
            else if n <= 65535 { out.push(0xdc); out.extend((n as u16).to_be_bytes()); }
            else { out.push(0xdd); out.extend((n as u32).to_be_bytes()); }
            for item in items { encode(item, out)?; }
        }
        Value::Object(items) => {
            let n = items.len();
            if n <= 15 { out.push(0x80 | n as u8); }
            else if n <= 65535 { out.push(0xde); out.extend((n as u16).to_be_bytes()); }
            else { out.push(0xdf); out.extend((n as u32).to_be_bytes()); }
            for (key, value) in items { encode(&Value::String(key.clone()), out)?; encode(value, out)?; }
        }
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;
    fn fixture(schedule: &str) -> Vec<u8> {
        let table = json!([
            {"PackShopTopID":TARGETS[0].0,"PurchaseScheduleID":schedule,"ScheduleID":"SC_RELEASE_A4b"},
            {"PackShopTopID":TARGETS[1].0,"PurchaseScheduleID":TARGETS[1].1,"ScheduleID":"SC_PACK_RELEASE_B4b"},
            {"PackShopTopID":"normal","PurchaseScheduleID":"SC_RELEASE","ScheduleID":"unchanged"}
        ]);
        let mut chunk = Vec::new(); encode(&table, &mut chunk).unwrap();
        // Uncompressed source reserves ample room; production source is LZ4-compressed.
        chunk.resize(chunk.len()+128,0);
        let real_len = chunk.iter().rposition(|b| *b != 0).unwrap()+1;
        let mut schedule = Vec::new();
        encode(&json!([{"ScheduleID":"SC_RELEASE","IsNoClose":true}]), &mut schedule).unwrap();
        let mut header=vec![0x82];
        encode(&json!("PackShopTop"),&mut header).unwrap();header.push(0x92);
        header.push(0xce);header.extend(0u32.to_be_bytes());
        header.push(0xce);header.extend((real_len as u32).to_be_bytes());
        encode(&json!("Schedule"),&mut header).unwrap();header.push(0x92);
        header.push(0xce);header.extend((chunk.len() as u32).to_be_bytes());
        header.push(0xce);header.extend((schedule.len() as u32).to_be_bytes());
        header.extend(chunk); header.extend(schedule); header
    }
    #[test]
    fn only_reopens_the_two_purchase_windows_and_is_idempotent() {
        let before=fixture(TARGETS[0].1);
        let (after,changed)=patch_memory(&before).unwrap();
        assert_eq!(changed,2);assert_eq!(before.len(),after.len());
        let tables=decode_master(&after).unwrap().tables;
        let rows=tables["PackShopTop"].as_array().unwrap();
        assert_eq!(rows[0]["PurchaseScheduleID"],"SC_RELEASE");
        assert_eq!(rows[1]["PurchaseScheduleID"],"SC_RELEASE");
        assert_eq!(rows[2]["ScheduleID"],"unchanged");
        let (again,changed)=patch_memory(&after).unwrap();
        assert_eq!(changed,0);assert_eq!(again,after);
    }
    #[test]
    fn refuses_an_unrecognized_purchase_window() {
        assert!(patch_memory(&fixture("UNKNOWN")).unwrap_err().to_string().contains("unrecognized"));
    }
    #[test]
    fn installed_master_when_provided() {
        let Ok(path) = std::env::var("PTCGP_TEST_MASTER_CIPHER") else { return };
        let content = u64::from_str_radix(&std::env::var("PTCGP_TEST_MASTER_CONTENT").unwrap(),16).unwrap();
        let original = std::fs::read(path).unwrap();
        let (patched, changed) = patch_cipher(&original,content).unwrap();
        assert_eq!(changed,2);
        assert_eq!(patched.len(),original.len());
        let (again,changed) = patch_cipher(&patched,content).unwrap();
        assert_eq!(changed,0); assert_eq!(again,patched);
        if let Ok(output) = std::env::var("PTCGP_TEST_PATCH_OUTPUT") {
            std::fs::write(output,patched).unwrap();
        }
    }

}
