//! Editing of the objects of one bundle: lookup by name and structure,
//! cloning of object groups with their internal references, saving.
use super::unity::{SerializedFile, UnityFs, Value};
use anyhow::{bail, ensure, Context, Result};
use std::collections::{BTreeMap, BTreeSet, HashMap, HashSet};

/// Deterministic generator, so that the same inputs give the same files.
pub struct Rng(u64);
impl Rng {
    pub fn new(seed: u64) -> Self {
        Self(seed)
    }
    pub fn next(&mut self) -> u64 {
        self.0 = self.0.wrapping_add(0x9e37_79b9_7f4a_7c15);
        let mut z = self.0;
        z = (z ^ (z >> 30)).wrapping_mul(0xbf58_476d_1ce4_e5b9);
        z = (z ^ (z >> 27)).wrapping_mul(0x94d0_49bb_1331_11eb);
        z ^ (z >> 31)
    }
}

pub struct Asset {
    fs: UnityFs,
    node: usize,
    file: SerializedFile,
    values: HashMap<i64, Value>,
    types: BTreeMap<i64, i32>,
    dirty: BTreeSet<i64>,
    pub new_objects: Vec<i64>,
    used: HashSet<i64>,
    pub rng: Rng,
}

pub fn pptr(pid: i64) -> Value {
    Value::new_pptr(0, pid)
}

impl Asset {
    pub fn open(bundle: &[u8], seed: u64) -> Result<Self> {
        let fs = UnityFs::read(bundle)?;
        let node = fs.serialized_index()?;
        let file = SerializedFile::parse(fs.nodes[node].data.clone())?;
        let mut values = HashMap::new();
        let mut types = BTreeMap::new();
        for pid in file.ids() {
            values.insert(pid, file.read(pid)?);
            types.insert(pid, file.type_index(pid)?);
        }
        let used = values.keys().copied().collect();
        Ok(Self { fs, node, file, values, types, dirty: BTreeSet::new(), new_objects: Vec::new(), used, rng: Rng::new(seed) })
    }

    pub fn ids(&self) -> impl Iterator<Item = i64> + '_ {
        self.types.keys().copied()
    }
    /// Name of the bundle's serialized file (`CAB-…`), as other bundles
    /// reference it.
    pub fn file_name(&self) -> &str {
        &self.fs.nodes[self.node].name
    }
    /// Paths of the files referenced by `m_FileID` 1, 2, …
    pub fn externals(&self) -> &[String] {
        &self.file.externals
    }
    /// Bytes of a stream file of the bundle (texture data), by the path
    /// stored in `m_StreamData`.
    pub fn stream(&self, path: &str, offset: usize, size: usize) -> Result<&[u8]> {
        let name = path.rsplit('/').next().unwrap_or(path);
        let node = self.fs.nodes.iter().find(|n| n.name == name).with_context(|| format!("stream {name} missing"))?;
        node.data.get(offset..offset.checked_add(size).context("stream range")?).context("stream range")
    }
    /// The pixels of a Texture2D, top row first.
    pub fn texture(&self, pid: i64) -> Result<image::RgbaImage> {
        let t = self.get(pid)?;
        let w = t.at("m_Width")?.as_i64()? as usize;
        let h = t.at("m_Height")?.as_i64()? as usize;
        let format = t.at("m_TextureFormat")?.as_i64()? as u32;
        let inline = match t.get("image data") {
            Some(Value::Bytes(b)) => b.as_slice(),
            _ => &[],
        };
        let data = if inline.is_empty() {
            let s = t.at("m_StreamData")?;
            self.stream(s.str_at("path")?, s.at("offset")?.as_i64()? as usize, s.at("size")?.as_i64()? as usize)?
        } else {
            inline
        };
        crate::unity_fast::decode_texture(data, w, h, format)
    }

    /// Replaces the pixels of a Texture2D of the same size: stored
    /// uncompressed (RGBA32) in the object itself, with its mip chain.
    pub fn set_texture(&mut self, pid: i64, img: &image::RgbaImage) -> Result<()> {
        let t = self.edit(pid)?;
        let (w, h) = (t.at("m_Width")?.as_i64()? as u32, t.at("m_Height")?.as_i64()? as u32);
        ensure!((img.width(), img.height()) == (w, h), "texture size {w}x{h}, image {}x{}", img.width(), img.height());
        let mips = t.at("m_MipCount")?.as_i64()?.max(1) as u32;
        let mut data = Vec::new();
        let mut level = img.clone();
        for i in 0..mips {
            // Unity stores rows bottom first.
            for row in (0..level.height()).rev() {
                let start = (row * level.width() * 4) as usize;
                data.extend_from_slice(&level.as_raw()[start..start + level.width() as usize * 4]);
            }
            if i + 1 < mips {
                let (nw, nh) = ((level.width() / 2).max(1), (level.height() / 2).max(1));
                level = image::imageops::resize(&level, nw, nh, image::imageops::FilterType::Triangle);
            }
        }
        t.set("m_TextureFormat", Value::I32(4))?;
        t.set("m_CompleteImageSize", Value::U32(data.len() as u32))?;
        t.set("image data", Value::Bytes(data))?;
        t.set("m_StreamData.offset", Value::U64(0))?;
        t.set("m_StreamData.size", Value::U32(0))?;
        t.set("m_StreamData.path", Value::str(""))?;
        Ok(())
    }

    /// The type name of an object (root of its type tree).
    pub fn kind(&self, pid: i64) -> &str {
        self.types
            .get(&pid)
            .and_then(|t| self.file.tree(*t).ok())
            .map(|t| &*t.ty)
            .unwrap_or("")
    }
    pub fn get(&self, pid: i64) -> Result<&Value> {
        self.values.get(&pid).with_context(|| format!("object {pid} missing"))
    }
    /// The object, marked as modified.
    pub fn edit(&mut self, pid: i64) -> Result<&mut Value> {
        self.dirty.insert(pid);
        self.values.get_mut(&pid).with_context(|| format!("object {pid} missing"))
    }
    pub fn name(&self, pid: i64) -> Option<&str> {
        self.values.get(&pid).and_then(|v| v.name())
    }

    pub fn find_all<'a>(&'a self, kind: &'a str, name: &'a str) -> impl Iterator<Item = i64> + 'a {
        self.ids().filter(move |p| self.kind(*p) == kind && self.name(*p) == Some(name))
    }
    /// The only object of `kind` named `name`.
    pub fn named(&self, kind: &str, name: &str) -> Result<i64> {
        let hits: Vec<_> = self.find_all(kind, name).collect();
        ensure!(hits.len() == 1, "{kind} {name}: {} found", hits.len());
        Ok(hits[0])
    }
    pub fn gameobject(&self, name: &str) -> Result<i64> {
        self.named("GameObject", name)
    }
    /// The only object having a field `field`.
    pub fn with_field(&self, field: &str) -> Result<i64> {
        let hits: Vec<_> = self.ids().filter(|p| self.values[p].has(field)).collect();
        ensure!(hits.len() == 1, "object with {field}: {} found", hits.len());
        Ok(hits[0])
    }
    pub fn components(&self, go: i64) -> Result<Vec<i64>> {
        self.get(go)?
            .array_at("m_Component")?
            .iter()
            .map(|c| c.local_at("component"))
            .collect()
    }
    pub fn component(&self, go: i64, kind: &str) -> Result<i64> {
        self.components(go)?
            .into_iter()
            .find(|c| self.kind(*c) == kind)
            .with_context(|| format!("{} has no {kind}", self.name(go).unwrap_or("?")))
    }
    pub fn transform(&self, go: i64) -> Result<i64> {
        self.components(go)?
            .into_iter()
            .find(|c| matches!(self.kind(*c), "Transform" | "RectTransform"))
            .with_context(|| format!("{} has no transform", self.name(go).unwrap_or("?")))
    }
    pub fn gameobject_of(&self, component: i64) -> Result<i64> {
        self.get(component)?.local_at("m_GameObject")
    }
    /// A GameObject, its components and all its descendants.
    pub fn subtree(&self, go: i64) -> Result<Vec<i64>> {
        let mut out = vec![go];
        out.extend(self.components(go)?);
        for child in self.get(self.transform(go)?)?.array_at("m_Children")? {
            out.extend(self.subtree(self.gameobject_of(child.local()?)?)?);
        }
        Ok(out)
    }
    /// A track, its child tracks, its in-file clip assets and markers.
    pub fn track_group(&self, track: i64) -> Result<Vec<i64>> {
        let mut out = vec![track];
        let t = self.get(track)?;
        if let Some(clips) = t.get("m_Clips") {
            for c in clips.as_array()? {
                let a = c.local_at("m_Asset")?;
                if a != 0 {
                    out.push(a);
                }
            }
        }
        if let Ok(markers) = t.array_at("m_Markers.m_Objects") {
            for m in markers {
                let m = m.local()?;
                if m != 0 {
                    out.push(m);
                }
            }
        }
        if let Some(children) = t.get("m_Children") {
            for c in children.as_array()? {
                out.extend(self.track_group(c.local()?)?);
            }
        }
        Ok(out)
    }
    pub fn timeline_group(&self, timeline: i64) -> Result<Vec<i64>> {
        let mut out = vec![timeline];
        let t = self.get(timeline)?;
        for tr in t.array_at("m_Tracks")? {
            out.extend(self.track_group(tr.local()?)?);
        }
        if let Some(m) = t.get("m_MarkerTrack") {
            let m = m.local()?;
            if m != 0 {
                out.extend(self.track_group(m)?);
            }
        }
        Ok(out)
    }
    /// The only track of `timeline` named `name`.
    pub fn track(&self, timeline: i64, name: &str) -> Result<i64> {
        let mut hits = Vec::new();
        for t in self.get(timeline)?.array_at("m_Tracks")? {
            let t = t.local()?;
            if self.name(t) == Some(name) {
                hits.push(t);
            }
        }
        ensure!(
            hits.len() == 1,
            "{}: track {name} x{}",
            self.name(timeline).unwrap_or("?"),
            hits.len()
        );
        Ok(hits[0])
    }

    pub fn new_id(&mut self) -> i64 {
        loop {
            let v = self.rng.next() as i64;
            if v != 0 && self.used.insert(v) {
                return v;
            }
        }
    }

    /// Adds `value` as a new object typed like `template`.
    pub fn add(&mut self, template: i64, value: Value) -> Result<i64> {
        let ty = *self.types.get(&template).context("template object missing")?;
        let pid = self.new_id();
        self.values.insert(pid, value);
        self.types.insert(pid, ty);
        self.dirty.insert(pid);
        self.new_objects.push(pid);
        Ok(pid)
    }

    /// Deep-copies `members`: references between members (and those of
    /// `extra`) point to the copies. `edit(original, copy)` adjusts each copy.
    pub fn clone_group(
        &mut self,
        members: &[i64],
        extra: &HashMap<i64, i64>,
        mut edit: impl FnMut(&Self, i64, &mut Value) -> Result<()>,
    ) -> Result<HashMap<i64, i64>> {
        let mut map: HashMap<i64, i64> = extra.clone();
        let mut ids = Vec::with_capacity(members.len());
        for m in members {
            let id = self.new_id();
            map.insert(*m, id);
            ids.push(id);
        }
        for (m, id) in members.iter().zip(ids) {
            let mut v = self.get(*m)?.clone();
            let mut failed = None;
            v.walk_pptrs(&mut |p| {
                if let Ok((0, path)) = p.pptr() {
                    if let Some(new) = map.get(&path) {
                        if let Err(e) = p.set("m_PathID", Value::I64(*new)) {
                            failed = Some(e);
                        }
                    }
                }
            });
            if let Some(e) = failed {
                return Err(e);
            }
            edit(self, *m, &mut v)?;
            let ty = self.types[m];
            self.values.insert(id, v);
            self.types.insert(id, ty);
            self.dirty.insert(id);
            self.new_objects.push(id);
        }
        Ok(members.iter().map(|m| (*m, map[m])).collect())
    }

    /// The serialized file with every change.
    fn serialized(&self) -> Result<Vec<u8>> {
        let mut changes = BTreeMap::new();
        for pid in &self.dirty {
            let bytes = self.file.write(self.types[pid], &self.values[pid]).with_context(|| format!("object {pid}"))?;
            if self.file.contains(*pid) && self.file.bytes(*pid)? == bytes.as_slice() {
                continue;
            }
            changes.insert(*pid, bytes);
        }
        self.file.patched(&self.types, &changes)
    }

    /// Adds the new objects (and `extra` external references) to the preload
    /// range of the bundle's only container entry, so they load with it.
    pub fn preload_new_objects(&mut self, extra: &[Value]) -> Result<()> {
        let ab = self
            .ids()
            .find(|p| self.kind(*p) == "AssetBundle")
            .context("bundle has no AssetBundle object")?;
        let mut added: Vec<Value> = self.new_objects.iter().map(|p| pptr(*p)).collect();
        added.extend(extra.iter().cloned());
        let v = self.edit(ab)?;
        let containers = v.array_at("m_Container")?;
        ensure!(containers.len() == 1, "expected one container entry");
        let info = &containers[0].pair()?.1;
        let start = info.at("preloadIndex")?.as_i64()? as usize;
        let size = info.at("preloadSize")?.as_i64()? as usize;
        let table_len = v.array_at("m_PreloadTable")?.len();
        ensure!(start + size == table_len, "prefab preload range is not last");
        let n = added.len();
        v.array_at_mut("m_PreloadTable")?.extend(added);
        let info = &mut v.array_at_mut("m_Container")?[0].pair_mut()?.1;
        info.set("preloadSize", Value::I32((size + n) as i32))?;
        Ok(())
    }

    /// The bundle file with every change.
    pub fn save(&self) -> Result<Vec<u8>> {
        Ok(self.fs.write_replacing(self.node, &self.serialized()?))
    }
}

/// Fails with a clear message when a condition on the game's structure does
/// not hold (the modification is then reported incompatible).
pub fn expect(cond: bool, what: &str) -> Result<()> {
    if !cond {
        bail!("game structure changed: {what}");
    }
    Ok(())
}
