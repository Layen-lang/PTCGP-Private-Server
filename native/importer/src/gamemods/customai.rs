//! Custom battle AI: the game's battle AI model replaced with a model file
//! chosen in the application. The game reads that one file for its AI
//! opponents in solo battles and for the Auto button of versus battles (the
//! autoBattle game module), so both play with the chosen model.
//!
//! The model must have the interface of the game's own (`battle.ort`, ONNX
//! Runtime format): the same named inputs, the outputs `policy`, `value` and
//! `return`, and a `data_version` the game accepts. Only the file is
//! replaced; settings: `{"model", "sha256", "path"}` (the path is added by
//! the server for the build, not stored).
use super::Workspace;
use anyhow::{ensure, Context, Result};
use serde_json::{json, Value as Json};
use std::fs;

/// The game's battle AI model among the Default assets.
pub const MODEL: &str = "Assets/Lettuce/_Data/Raw/Common/AI/battle.ort";

pub fn apply(ws: &mut Workspace, settings: &Json) -> Result<Json> {
    let path = settings.get("path").and_then(Json::as_str).filter(|p| !p.is_empty()).context("no model chosen")?;
    let data = fs::read(path).with_context(|| format!("model {path}"))?;
    ensure!(is_ort(&data), "{path} is not an ONNX Runtime (.ort) model");
    ws.asset(MODEL).context("game structure changed: the battle AI model is missing")?;
    ws.set_asset(MODEL, data);
    Ok(json!({}))
}

/// An ONNX Runtime model file: a flatbuffer with the `ORTM` identifier.
pub fn is_ort(data: &[u8]) -> bool {
    data.len() > 64 && data.get(4..8) == Some(b"ORTM")
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn recognizes_ort_files() {
        let mut data = vec![0u8; 128];
        assert!(!is_ort(&data));
        data[4..8].copy_from_slice(b"ORTM");
        assert!(is_ort(&data));
        assert!(!is_ort(b"\x14\0\0\0ORTM"));
    }
}
