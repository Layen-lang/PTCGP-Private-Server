//! Game modifications: game files rebuilt from the originals of the
//! installed game version, delivered under new names next to the originals.
//!
//! `gamemods build REQUEST OUT` reads the original indexes and assets (from
//! the PC copy of the originals, or from the device, which fills that copy),
//! applies every enabled modification and writes the new blobs and indexes to
//! `OUT/files/` with `OUT/manifest.json`. Modifications find what they change
//! by name and structure, never by game version: when the structure changes,
//! only the affected modification is reported incompatible.
//!
//! Adding a modification: a module with `apply(&mut Workspace, &settings)`
//! returning its server constraints, and one line in [`MODIFICATIONS`].
pub mod aladin;
pub mod asset;
mod boosters;
pub mod clips;
mod customai;
mod darkmode;
mod common_strings;
pub mod master;
pub mod unity;

use anyhow::{bail, ensure, Context, Result};
use serde::Deserialize;
use serde_json::{json, Value as Json};
use std::{collections::BTreeMap, fs, path::{Path, PathBuf}};

/// Version of the generated files; a build cache made by another engine is
/// rebuilt.
pub const ENGINE: u32 = 13;

type Apply = fn(&mut Workspace, &Json) -> Result<Json>;

/// Every modification: id and entry point.
const MODIFICATIONS: &[(&str, Apply)] =
    &[("boosters", boosters::apply), ("customBattleAI", customai::apply), ("darkMode", darkmode::apply)];

const ASSETS: &str = "Default";
const MASTER: &str = "aladin";

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct Request {
    /// PC copy of the original files of this game version.
    originals: PathBuf,
    asset_index: String,
    master_index: String,
    modifications: Vec<Enabled>,
}
#[derive(Deserialize)]
struct Enabled {
    id: String,
    #[serde(default)]
    settings: Json,
}

/// Original files: the PC copy first, then the device (copied to the PC).
struct Originals {
    dir: PathBuf,
    device: Option<crate::live_source::Device>,
    read: Vec<String>,
}
impl Originals {
    fn device(&mut self) -> Result<&crate::live_source::Device> {
        if self.device.is_none() {
            self.device = Some(crate::live_source::Device::open()?);
        }
        Ok(self.device.as_ref().unwrap())
    }
    fn get(&mut self, path: &str, fetch: impl FnOnce(&mut Self) -> Result<Vec<u8>>) -> Result<Vec<u8>> {
        let local = self.dir.join(path);
        if !self.read.iter().any(|p| p == path) {
            self.read.push(path.to_owned());
        }
        if let Ok(data) = fs::read(&local) {
            return Ok(data);
        }
        let data = fetch(self)?;
        fs::create_dir_all(local.parent().context("original path")?)?;
        let partial = local.with_extension("partial");
        fs::write(&partial, &data)?;
        fs::rename(&partial, &local)?;
        Ok(data)
    }
    fn file(&mut self, path: &str) -> Result<Vec<u8>> {
        self.get(path, |s| s.device()?.file(path))
    }
    /// The release index of `namespace` named `hash`. A copy kept on the PC
    /// that does not match its name is read again from the device: it may
    /// have been read while a game modification build stood in its place.
    fn index(&mut self, namespace: &str, hash: u64) -> Result<Vec<u8>> {
        let path = aladin::index_path(namespace, hash);
        let data = self.file(&path)?;
        if aladin::hash(&data) == hash {
            return Ok(data);
        }
        let _ = fs::remove_file(self.dir.join(&path));
        let data = self.file(&path)?;
        if aladin::hash(&data) != hash {
            let _ = fs::remove_file(self.dir.join(&path));
            bail!(
                "the original {namespace} index {} is not on the emulator: it holds a modified copy (game modifications installed by another copy of the app?); restore the original game, or let the game download its data again",
                aladin::hex(hash)
            );
        }
        Ok(data)
    }
    fn blob(&mut self, namespace: &str, row: aladin::Row) -> Result<Vec<u8>> {
        let path = aladin::blob_path(namespace, row.blob);
        let data = self.get(&path, |s| s.device()?.blob(namespace, &aladin::hex(row.blob), row.blob_size as usize))?;
        if aladin::hash(&data) != row.blob {
            let _ = fs::remove_file(self.dir.join(&path));
            bail!("original {path} is damaged");
        }
        Ok(data)
    }
}

/// The files being modified: plain contents of the original and modified
/// assets of both namespaces.
pub struct Workspace {
    originals: Originals,
    assets: aladin::Index,
    master: aladin::Index,
    key: Option<[u8; 32]>,
    changed: BTreeMap<(String, String), Vec<u8>>,
}

impl Workspace {
    fn load(&mut self, namespace: &str, name: &str) -> Result<Vec<u8>> {
        if let Some(d) = self.changed.get(&(namespace.to_owned(), name.to_owned())) {
            return Ok(d.clone());
        }
        let row = if namespace == ASSETS { self.assets.row(name)? } else { self.master.row(name)? };
        let blob = self.originals.blob(namespace, row)?;
        let key = if namespace == ASSETS && row.key != 0 { Some(self.default_key(row.key)?) } else { None };
        aladin::open(key.as_ref(), row, &blob).with_context(|| format!("original {name}"))
    }
    fn default_key(&mut self, id: u64) -> Result<[u8; 32]> {
        if let Some(k) = self.key {
            return Ok(k);
        }
        let h = aladin::hex(id);
        let file = self.originals.file(&format!("DefaultMasterData/blob/{}/{h}.aladin", &h[..2]))?;
        let key = crate::crypto::default_key(id, &file)?;
        self.key = Some(key);
        Ok(key)
    }
    /// The current content of a Default asset (a plain bundle).
    pub fn asset(&mut self, name: &str) -> Result<Vec<u8>> {
        self.load(ASSETS, name)
    }
    /// Names of the Default assets starting with `prefix`, sorted.
    pub fn asset_names(&self, prefix: &str) -> Vec<String> {
        let mut names: Vec<_> = self.assets.names().filter(|n| n.starts_with(prefix)).map(str::to_owned).collect();
        names.sort();
        names
    }
    pub fn set_asset(&mut self, name: &str, plain: Vec<u8>) {
        self.changed.insert((ASSETS.to_owned(), name.to_owned()), plain);
    }
    /// The current content of a master data asset (e.g. `MasterMemory.bytes`).
    pub fn master(&mut self, name: &str) -> Result<Vec<u8>> {
        self.load(MASTER, name)
    }
    pub fn set_master(&mut self, name: &str, plain: Vec<u8>) {
        self.changed.insert((MASTER.to_owned(), name.to_owned()), plain);
    }
}

fn progress(phase: &str, extra: Json) {
    let mut v = json!({ "phase": phase });
    if let (Some(o), Json::Object(e)) = (v.as_object_mut(), extra) {
        o.extend(e);
    }
    println!("{v}");
}

fn valid_hash(h: &str) -> Result<u64> {
    ensure!(h.len() == 16 && h.bytes().all(|b| b.is_ascii_hexdigit()), "invalid index hash {h}");
    Ok(u64::from_str_radix(h, 16)?)
}

fn build(request: &Path, out: &Path) -> Result<()> {
    let req: Request = serde_json::from_slice(&fs::read(request)?).context("build request")?;
    let asset_hash = valid_hash(&req.asset_index)?;
    let master_hash = valid_hash(&req.master_index)?;
    let mut originals = Originals { dir: req.originals.clone(), device: None, read: Vec::new() };
    progress("originals", json!({}));
    let asset_index = originals.index(ASSETS, asset_hash)?;
    let master_index = originals.index(MASTER, master_hash)?;
    let mut ws = Workspace {
        originals,
        assets: aladin::Index::parse(asset_index)?,
        master: aladin::Index::parse(master_index)?,
        key: None,
        changed: BTreeMap::new(),
    };

    let mut reports = Vec::new();
    let mut constraints = serde_json::Map::new();
    for enabled in &req.modifications {
        let Some((_, apply)) = MODIFICATIONS.iter().find(|(id, _)| *id == enabled.id) else {
            reports.push(json!({"id": enabled.id, "status": "unknown"}));
            continue;
        };
        progress("modification", json!({"id": enabled.id}));
        let before = ws.changed.clone();
        match apply(&mut ws, &enabled.settings) {
            Ok(Json::Object(c)) => {
                constraints.insert(enabled.id.clone(), Json::Object(c));
                reports.push(json!({"id": enabled.id, "status": "applied"}));
            }
            Ok(_) => {
                reports.push(json!({"id": enabled.id, "status": "applied"}));
            }
            Err(e) => {
                ws.changed = before;
                let message = format!("{e:#}");
                let status = if message.contains("game structure changed") { "incompatible" } else { "failed" };
                reports.push(json!({"id": enabled.id, "status": status, "message": message}));
            }
        }
    }

    progress("write", json!({}));
    let files_dir = out.join("files");
    fs::create_dir_all(&files_dir)?;
    let mut files = Vec::new();
    let mut write = |path: String, data: &[u8]| -> Result<()> {
        let p = files_dir.join(&path);
        fs::create_dir_all(p.parent().context("output path")?)?;
        fs::write(p, data)?;
        files.push(path);
        Ok(())
    };
    let changed = std::mem::take(&mut ws.changed);
    for ((namespace, name), plain) in &changed {
        let (row, key) = if namespace == ASSETS {
            let row = ws.assets.row(name)?;
            // Some assets are stored plain (key 0): no key to look up.
            (row, if row.key != 0 { Some(ws.default_key(row.key)?) } else { None })
        } else {
            (ws.master.row(name)?, None)
        };
        let (new, blob) = aladin::seal(key.as_ref(), row, plain);
        ensure!(aladin::open(key.as_ref(), new, &blob)? == *plain, "{name}: encryption check failed");
        write(aladin::blob_path(namespace, new.blob), &blob)?;
        if namespace == ASSETS { ws.assets.set_row(name, new)? } else { ws.master.set_row(name, new)? }
    }
    let mut index = |namespace: &str, idx: &aladin::Index, base: u64, touched: bool| -> Result<String> {
        if !touched {
            return Ok(aladin::hex(base));
        }
        let h = aladin::hash(idx.bytes());
        write(aladin::index_path(namespace, h), idx.bytes())?;
        Ok(aladin::hex(h))
    };
    let new_assets = index(ASSETS, &ws.assets, asset_hash, changed.keys().any(|(n, _)| n == ASSETS))?;
    let new_master = index(MASTER, &ws.master, master_hash, changed.keys().any(|(n, _)| n == MASTER))?;
    let originals: Vec<_> = ws.originals.read.iter().filter(|p| p.starts_with("Sharin.Resources/")).cloned().collect();
    let manifest = json!({
        "engine": ENGINE,
        "base": {"asset": req.asset_index, "master": req.master_index},
        "index": {"asset": new_assets, "master": new_master},
        "files": files,
        "originals": originals,
        "modifications": reports,
        "constraints": constraints,
    });
    fs::write(out.join("manifest.json"), serde_json::to_vec_pretty(&manifest)?)?;
    progress("complete", json!({"index": manifest["index"]}));
    Ok(())
}

/// `gamemods build REQUEST OUT` or `gamemods version`.
pub fn run(args: &[String]) -> Result<()> {
    match args.first().map(String::as_str) {
        Some("version") => {
            println!("{}", json!({"engine": ENGINE, "modifications": MODIFICATIONS.iter().map(|m| m.0).collect::<Vec<_>>()}));
            Ok(())
        }
        Some("build") if args.len() == 3 => build(Path::new(&args[1]), Path::new(&args[2])),
        _ => bail!("usage: gamemods build REQUEST OUT | gamemods version"),
    }
}
