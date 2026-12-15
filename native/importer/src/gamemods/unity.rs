//! Unity containers edited by the game modifications: UnityFS bundles,
//! SerializedFile v22 and objects read and written through the file's own
//! type trees, so no class layout is hardcoded.
//!
//! A serialized file is patched, not re-serialized: its metadata (types,
//! scripts, externals) is kept byte for byte, existing object data stays in
//! place, only the object table changes, and new or modified objects are
//! appended to the data section.
use super::common_strings::COMMON_STRINGS;
use anyhow::{bail, ensure, Context, Result};
use std::{collections::BTreeMap, sync::Arc};

struct Cur<'a> {
    d: &'a [u8],
    p: usize,
}
impl<'a> Cur<'a> {
    fn new(d: &'a [u8]) -> Self {
        Self { d, p: 0 }
    }
    fn take(&mut self, n: usize) -> Result<&'a [u8]> {
        let end = self.p.checked_add(n).context("offset overflow")?;
        let out = self.d.get(self.p..end).context("truncated Unity data")?;
        self.p = end;
        Ok(out)
    }
    fn arr<const N: usize>(&mut self) -> Result<[u8; N]> {
        Ok(self.take(N)?.try_into()?)
    }
    fn align(&mut self, n: usize) -> Result<()> {
        self.take((n - self.p % n) % n).map(|_| ())
    }
    fn cstr(&mut self) -> Result<String> {
        let n = self.d[self.p..]
            .iter()
            .position(|v| *v == 0)
            .context("unterminated string")?;
        let s = std::str::from_utf8(self.take(n)?)?.to_owned();
        self.p += 1;
        Ok(s)
    }
    fn u8(&mut self) -> Result<u8> {
        Ok(self.take(1)?[0])
    }
    fn le_u16(&mut self) -> Result<u16> {
        Ok(u16::from_le_bytes(self.arr()?))
    }
    fn le_u32(&mut self) -> Result<u32> {
        Ok(u32::from_le_bytes(self.arr()?))
    }
    fn le_i32(&mut self) -> Result<i32> {
        Ok(i32::from_le_bytes(self.arr()?))
    }
    fn le_i64(&mut self) -> Result<i64> {
        Ok(i64::from_le_bytes(self.arr()?))
    }
    fn be_u16(&mut self) -> Result<u16> {
        Ok(u16::from_be_bytes(self.arr()?))
    }
    fn be_u32(&mut self) -> Result<u32> {
        Ok(u32::from_be_bytes(self.arr()?))
    }
    fn be_u64(&mut self) -> Result<u64> {
        Ok(u64::from_be_bytes(self.arr()?))
    }
}

// ---- type trees -------------------------------------------------------------

#[derive(Debug, Clone)]
pub struct TypeNode {
    pub ty: Arc<str>,
    pub name: Arc<str>,
    pub flags: u32,
    pub children: Vec<TypeNode>,
}
const ALIGN: u32 = 0x4000;

fn tree_string(local: &[u8], offset: u32) -> Result<Arc<str>> {
    let (buf, at) = if offset & 0x8000_0000 != 0 {
        (COMMON_STRINGS, (offset & 0x7fff_ffff) as usize)
    } else {
        (local, offset as usize)
    };
    let tail = buf.get(at..).context("type tree string offset")?;
    let end = tail.iter().position(|b| *b == 0).context("type tree string")?;
    Ok(Arc::from(std::str::from_utf8(&tail[..end])?))
}

fn parse_tree(r: &mut Cur) -> Result<TypeNode> {
    let count = r.le_u32()? as usize;
    let strings = r.le_u32()? as usize;
    ensure!(count > 0 && count < 1_000_000, "invalid type tree size");
    let raw = r.take(count.checked_mul(32).context("type tree overflow")?)?;
    let local = r.take(strings)?;
    let mut flat = Vec::with_capacity(count);
    for n in raw.chunks(32) {
        let mut c = Cur::new(n);
        c.le_u16()?;
        let level = c.u8()? as usize;
        c.u8()?;
        let ty = tree_string(local, c.le_u32()?)?;
        let name = tree_string(local, c.le_u32()?)?;
        c.le_i32()?;
        c.le_i32()?;
        let flags = c.le_u32()?;
        flat.push((level, TypeNode { ty, name, flags, children: Vec::new() }));
    }
    // Rebuild the hierarchy from the depth-first levels.
    let mut stack: Vec<(usize, TypeNode)> = Vec::new();
    for (level, node) in flat {
        while stack.last().is_some_and(|(l, _)| *l >= level) {
            let (_, done) = stack.pop().unwrap();
            stack.last_mut().context("type tree root")?.1.children.push(done);
        }
        ensure!(stack.len() == level, "type tree levels");
        stack.push((level, node));
    }
    while stack.len() > 1 {
        let (_, done) = stack.pop().unwrap();
        stack.last_mut().unwrap().1.children.push(done);
    }
    Ok(stack.pop().context("empty type tree")?.1)
}

// ---- values -------------------------------------------------------------------

/// An object field. Numbers keep their stored type so that reading and
/// writing an object gives the same bytes; the writer converts any number to
/// the type of the tree node, so new values may use any numeric variant.
#[derive(Debug, Clone, PartialEq)]
pub enum Value {
    Bool(u8),
    I8(i8),
    U8(u8),
    I16(i16),
    U16(u16),
    I32(i32),
    U32(u32),
    I64(i64),
    U64(u64),
    F32(f32),
    F64(f64),
    Str(Vec<u8>),
    Bytes(Vec<u8>),
    Array(Vec<Value>),
    Pair(Box<(Value, Value)>),
    Struct(Vec<(Arc<str>, Value)>),
}

impl Value {
    pub fn get(&self, key: &str) -> Option<&Value> {
        match self {
            Value::Struct(fields) => fields.iter().find(|(k, _)| &**k == key).map(|(_, v)| v),
            _ => None,
        }
    }
    pub fn get_mut(&mut self, key: &str) -> Option<&mut Value> {
        match self {
            Value::Struct(fields) => fields.iter_mut().find(|(k, _)| &**k == key).map(|(_, v)| v),
            _ => None,
        }
    }
    /// The field at a dotted path, e.g. `m_MuscleClip.m_StopTime`.
    pub fn at(&self, path: &str) -> Result<&Value> {
        let mut v = self;
        for key in path.split('.') {
            v = v.get(key).with_context(|| format!("missing field {path}"))?;
        }
        Ok(v)
    }
    pub fn at_mut(&mut self, path: &str) -> Result<&mut Value> {
        let mut v = self;
        for key in path.split('.') {
            v = v.get_mut(key).with_context(|| format!("missing field {path}"))?;
        }
        Ok(v)
    }
    pub fn has(&self, key: &str) -> bool {
        self.get(key).is_some()
    }
    pub fn as_f64(&self) -> Result<f64> {
        Ok(match *self {
            Value::Bool(v) | Value::U8(v) => v as f64,
            Value::I8(v) => v as f64,
            Value::I16(v) => v as f64,
            Value::U16(v) => v as f64,
            Value::I32(v) => v as f64,
            Value::U32(v) => v as f64,
            Value::I64(v) => v as f64,
            Value::U64(v) => v as f64,
            Value::F32(v) => v as f64,
            Value::F64(v) => v,
            _ => bail!("not a number"),
        })
    }
    pub fn as_i64(&self) -> Result<i64> {
        Ok(match *self {
            Value::Bool(v) | Value::U8(v) => v as i64,
            Value::I8(v) => v as i64,
            Value::I16(v) => v as i64,
            Value::U16(v) => v as i64,
            Value::I32(v) => v as i64,
            Value::U32(v) => v as i64,
            Value::I64(v) => v,
            Value::U64(v) => v as i64,
            _ => bail!("not an integer"),
        })
    }
    pub fn as_str(&self) -> Result<&str> {
        match self {
            Value::Str(s) => Ok(std::str::from_utf8(s)?),
            _ => bail!("not a string"),
        }
    }
    pub fn str_at(&self, path: &str) -> Result<&str> {
        self.at(path)?.as_str()
    }
    pub fn name(&self) -> Option<&str> {
        self.get("m_Name").and_then(|v| v.as_str().ok())
    }
    pub fn as_array(&self) -> Result<&Vec<Value>> {
        match self {
            Value::Array(a) => Ok(a),
            _ => bail!("not an array"),
        }
    }
    pub fn as_array_mut(&mut self) -> Result<&mut Vec<Value>> {
        match self {
            Value::Array(a) => Ok(a),
            _ => bail!("not an array"),
        }
    }
    pub fn array_at(&self, path: &str) -> Result<&Vec<Value>> {
        self.at(path)?.as_array()
    }
    pub fn array_at_mut(&mut self, path: &str) -> Result<&mut Vec<Value>> {
        self.at_mut(path)?.as_array_mut()
    }
    pub fn pair(&self) -> Result<&(Value, Value)> {
        match self {
            Value::Pair(p) => Ok(p),
            _ => bail!("not a pair"),
        }
    }
    pub fn pair_mut(&mut self) -> Result<&mut (Value, Value)> {
        match self {
            Value::Pair(p) => Ok(p),
            _ => bail!("not a pair"),
        }
    }
    pub fn str(s: &str) -> Value {
        Value::Str(s.as_bytes().to_vec())
    }
    /// `(m_FileID, m_PathID)` of a PPtr.
    pub fn pptr(&self) -> Result<(i64, i64)> {
        Ok((self.at("m_FileID")?.as_i64()?, self.at("m_PathID")?.as_i64()?))
    }
    /// The path ID of a PPtr to an object of the same file (0 otherwise).
    pub fn local(&self) -> Result<i64> {
        let (file, path) = self.pptr()?;
        Ok(if file == 0 { path } else { 0 })
    }
    pub fn local_at(&self, path: &str) -> Result<i64> {
        self.at(path)?.local()
    }
    pub fn is_pptr(&self) -> bool {
        matches!(self, Value::Struct(f) if f.len() == 2 && &*f[0].0 == "m_FileID" && &*f[1].0 == "m_PathID")
    }
    pub fn new_pptr(file: i64, path: i64) -> Value {
        Value::Struct(vec![(Arc::from("m_FileID"), Value::I32(file as i32)), (Arc::from("m_PathID"), Value::I64(path))])
    }
    /// Calls `f` on every PPtr of the value.
    pub fn walk_pptrs(&mut self, f: &mut dyn FnMut(&mut Value)) {
        if self.is_pptr() {
            f(self);
            return;
        }
        match self {
            Value::Array(items) => items.iter_mut().for_each(|v| v.walk_pptrs(f)),
            Value::Pair(p) => {
                p.0.walk_pptrs(f);
                p.1.walk_pptrs(f);
            }
            Value::Struct(fields) => fields.iter_mut().for_each(|(_, v)| v.walk_pptrs(f)),
            _ => {}
        }
    }
    pub fn set(&mut self, path: &str, value: Value) -> Result<()> {
        *self.at_mut(path)? = value;
        Ok(())
    }
}

/// Managed reference types of a file and whether a registry is being read
/// (a registry nested in referenced data is not serialized).
#[derive(Clone, Copy)]
struct Ctx<'a> {
    refs: &'a [RefType],
    in_registry: bool,
}

pub struct RefType {
    class: String,
    namespace: String,
    assembly: String,
    tree: TypeNode,
}

impl Ctx<'_> {
    /// The tree of the data of a ReferencedObject (None for a null entry).
    fn ref_tree(&self, object: &[(Arc<str>, Value)]) -> Result<Option<&TypeNode>> {
        let ty = object.iter().find(|(k, _)| &**k == "type").map(|(_, v)| v).context("referenced object type")?;
        let class = ty.str_at("class")?;
        if class.is_empty() {
            return Ok(None);
        }
        let (ns, asm) = (ty.str_at("ns")?, ty.str_at("asm")?);
        self.refs
            .iter()
            .find(|t| t.class == class && t.namespace == ns && t.assembly == asm)
            .map(|t| Some(&t.tree))
            .with_context(|| format!("referenced type {ns}.{class} missing"))
    }
}

fn read_value(node: &TypeNode, r: &mut Cur, ctx: Ctx) -> Result<Value> {
    let mut align = node.flags & ALIGN != 0;
    let v = match &*node.ty {
        "SInt8" => Value::I8(r.u8()? as i8),
        "UInt8" | "char" => Value::U8(r.u8()?),
        "bool" => Value::Bool(r.u8()?),
        "short" | "SInt16" => Value::I16(i16::from_le_bytes(r.arr()?)),
        "unsigned short" | "UInt16" => Value::U16(r.le_u16()?),
        "int" | "SInt32" => Value::I32(r.le_i32()?),
        "unsigned int" | "UInt32" | "Type*" => Value::U32(r.le_u32()?),
        "long long" | "SInt64" => Value::I64(r.le_i64()?),
        "unsigned long long" | "UInt64" | "FileSize" => Value::U64(u64::from_le_bytes(r.arr()?)),
        "float" => Value::F32(f32::from_le_bytes(r.arr()?)),
        "double" => Value::F64(f64::from_le_bytes(r.arr()?)),
        "string" => {
            let n = r.le_i32()?;
            ensure!(n >= 0, "negative string length");
            align = true;
            Value::Str(r.take(n as usize)?.to_vec())
        }
        "TypelessData" => {
            let n = r.le_i32()?;
            ensure!(n >= 0, "negative data length");
            Value::Bytes(r.take(n as usize)?.to_vec())
        }
        "pair" => {
            ensure!(node.children.len() == 2, "pair layout");
            let a = read_value(&node.children[0], r, ctx)?;
            let b = read_value(&node.children[1], r, ctx)?;
            Value::Pair(Box::new((a, b)))
        }
        "ReferencedObject" => {
            let mut fields = Vec::with_capacity(node.children.len());
            for c in &node.children {
                let v = if &*c.ty == "ReferencedObjectData" {
                    match ctx.ref_tree(&fields)? {
                        Some(tree) => read_value(tree, r, ctx)?,
                        None => Value::Struct(Vec::new()),
                    }
                } else {
                    read_value(c, r, ctx)?
                };
                fields.push((c.name.clone(), v));
            }
            Value::Struct(fields)
        }
        _ if node.children.first().is_some_and(|c| &*c.ty == "Array") => {
            let array = &node.children[0];
            align |= array.flags & ALIGN != 0;
            ensure!(array.children.len() == 2, "array layout");
            let n = r.le_i32()?;
            ensure!(n >= 0 && (n as usize) <= r.d.len(), "invalid array length");
            let item = &array.children[1];
            let mut items = Vec::with_capacity(n as usize);
            for _ in 0..n {
                items.push(read_value(item, r, ctx)?);
            }
            Value::Array(items)
        }
        _ => {
            let mut fields = Vec::with_capacity(node.children.len());
            let mut inner = ctx;
            for c in &node.children {
                if &*c.ty == "ManagedReferencesRegistry" {
                    if ctx.in_registry {
                        continue;
                    }
                    inner.in_registry = true;
                }
                fields.push((c.name.clone(), read_value(c, r, inner)?));
            }
            Value::Struct(fields)
        }
    };
    if align {
        r.align(4)?;
    }
    Ok(v)
}

fn pad(out: &mut Vec<u8>) {
    out.resize(out.len().div_ceil(4) * 4, 0);
}

fn write_value(node: &TypeNode, v: &Value, out: &mut Vec<u8>, ctx: Ctx) -> Result<()> {
    let mut align = node.flags & ALIGN != 0;
    let num = || v.as_f64().with_context(|| format!("{} is not a number", node.name));
    let int = || v.as_i64().with_context(|| format!("{} is not an integer", node.name));
    match &*node.ty {
        "SInt8" | "UInt8" | "char" | "bool" => out.push(int()? as u8),
        "short" | "SInt16" | "unsigned short" | "UInt16" => out.extend((int()? as u16).to_le_bytes()),
        "int" | "SInt32" | "unsigned int" | "UInt32" | "Type*" => out.extend((int()? as u32).to_le_bytes()),
        "long long" | "SInt64" | "unsigned long long" | "UInt64" | "FileSize" => {
            let x = match v {
                Value::U64(x) => *x,
                _ => int()? as u64,
            };
            out.extend(x.to_le_bytes())
        }
        "float" => out.extend((num()? as f32).to_le_bytes()),
        "double" => out.extend(num()?.to_le_bytes()),
        "string" => {
            let Value::Str(s) = v else { bail!("{} is not a string", node.name) };
            out.extend((s.len() as i32).to_le_bytes());
            out.extend(s);
            align = true;
        }
        "TypelessData" => {
            let Value::Bytes(s) = v else { bail!("{} is not data", node.name) };
            out.extend((s.len() as i32).to_le_bytes());
            out.extend(s);
        }
        "pair" => {
            let p = v.pair().with_context(|| format!("{} is not a pair", node.name))?;
            write_value(&node.children[0], &p.0, out, ctx)?;
            write_value(&node.children[1], &p.1, out, ctx)?;
        }
        "ReferencedObject" => {
            let Value::Struct(fields) = v else { bail!("{} is not a structure", node.name) };
            ensure!(fields.len() == node.children.len(), "{}: field count differs", node.name);
            for (c, (name, value)) in node.children.iter().zip(fields) {
                ensure!(c.name == *name, "{}: field {} expected, {} found", node.name, c.name, name);
                if &*c.ty == "ReferencedObjectData" {
                    if let Some(tree) = ctx.ref_tree(fields)? {
                        write_value(tree, value, out, ctx)?;
                    }
                } else {
                    write_value(c, value, out, ctx)?;
                }
            }
        }
        _ if node.children.first().is_some_and(|c| &*c.ty == "Array") => {
            let array = &node.children[0];
            align |= array.flags & ALIGN != 0;
            let items = v.as_array().with_context(|| format!("{} is not an array", node.name))?;
            out.extend((items.len() as i32).to_le_bytes());
            for item in items {
                write_value(&array.children[1], item, out, ctx)?;
            }
        }
        _ => {
            let Value::Struct(fields) = v else { bail!("{} is not a structure", node.name) };
            let mut inner = ctx;
            let mut values = fields.iter();
            for c in &node.children {
                if &*c.ty == "ManagedReferencesRegistry" {
                    if ctx.in_registry {
                        continue;
                    }
                    inner.in_registry = true;
                }
                let (name, value) = values.next().with_context(|| format!("{}: field {} missing", node.name, c.name))?;
                ensure!(c.name == *name, "{}: field {} expected, {} found", node.name, c.name, name);
                write_value(c, value, out, inner)?;
            }
            ensure!(values.next().is_none(), "{}: extra fields", node.name);
        }
    }
    if align {
        pad(out);
    }
    Ok(())
}

// ---- serialized files -----------------------------------------------------------

pub struct SerializedType {
    pub class_id: i32,
    pub tree: Option<TypeNode>,
}

#[derive(Clone, Copy)]
struct Entry {
    start: usize,
    size: usize,
    type_index: i32,
}

pub struct SerializedFile {
    original: Vec<u8>,
    data_offset: usize,
    table: usize,
    entries_at: usize,
    table_end: usize,
    pub types: Vec<SerializedType>,
    refs: Vec<RefType>,
    entries: BTreeMap<i64, Entry>,
    /// Paths of the files referenced by `m_FileID` 1, 2, …
    pub externals: Vec<String>,
}

impl SerializedFile {
    pub fn parse(data: Vec<u8>) -> Result<Self> {
        let mut r = Cur::new(&data);
        r.take(8)?;
        let version = r.be_u32()?;
        ensure!(version == 22, "unsupported serialized file version {version}");
        r.take(4)?;
        ensure!(r.u8()? == 0, "big-endian serialized files are not supported");
        r.take(3)?;
        let meta_size = r.be_u32()? as usize;
        let file_size = r.be_u64()? as usize;
        let data_offset = r.be_u64()? as usize;
        r.take(8)?;
        ensure!(file_size == data.len(), "serialized file size differs");
        ensure!(48 + meta_size <= data_offset, "invalid metadata size");
        r.cstr()?;
        r.le_u32()?;
        let trees = r.u8()? != 0;
        let n = r.le_i32()?;
        ensure!((0..100_000).contains(&n), "invalid type count");
        let mut types = Vec::with_capacity(n as usize);
        for _ in 0..n {
            let class_id = r.le_i32()?;
            r.u8()?;
            r.take(2)?;
            if class_id == 114 {
                r.take(16)?;
            }
            r.take(16)?;
            let tree = if trees {
                let t = parse_tree(&mut r)?;
                let deps = r.le_i32()?;
                ensure!(deps >= 0, "invalid type dependencies");
                r.take(deps as usize * 4)?;
                Some(t)
            } else {
                None
            };
            types.push(SerializedType { class_id, tree });
        }
        let table = r.p;
        let count = r.le_i32()?;
        ensure!((0..10_000_000).contains(&count), "invalid object count");
        r.align(4)?;
        let entries_at = r.p;
        let mut entries = BTreeMap::new();
        for _ in 0..count {
            let pid = r.le_i64()?;
            let start = r.le_i64()? as usize;
            let size = r.le_u32()? as usize;
            let type_index = r.le_i32()?;
            ensure!((0..types.len() as i32).contains(&type_index), "invalid object type");
            ensure!(
                data_offset.checked_add(start).and_then(|s| s.checked_add(size)).is_some_and(|e| e <= data.len()),
                "invalid object range"
            );
            ensure!(entries.insert(pid, Entry { start, size, type_index }).is_none(), "duplicate object");
        }
        let table_end = r.p;
        ensure!(table_end <= 48 + meta_size, "object table outside metadata");
        let scripts = r.le_i32()?;
        ensure!(scripts >= 0, "invalid script count");
        for _ in 0..scripts {
            r.le_i32()?;
            r.align(4)?;
            r.le_i64()?;
        }
        let n = r.le_i32()?;
        ensure!(n >= 0, "invalid external count");
        let mut externals = Vec::with_capacity(n as usize);
        for _ in 0..n {
            r.cstr()?;
            r.take(20)?;
            externals.push(r.cstr()?);
        }
        let n = r.le_i32()?;
        ensure!((0..100_000).contains(&n), "invalid reference type count");
        let mut refs = Vec::with_capacity(n as usize);
        for _ in 0..n {
            r.le_i32()?;
            r.u8()?;
            let script = i16::from_le_bytes(r.arr()?);
            if script >= 0 {
                r.take(16)?;
            }
            r.take(16)?;
            if trees {
                let tree = parse_tree(&mut r)?;
                let (class, namespace, assembly) = (r.cstr()?, r.cstr()?, r.cstr()?);
                refs.push(RefType { class, namespace, assembly, tree });
            }
        }
        ensure!(r.p <= 48 + meta_size, "reference types outside metadata");
        Ok(Self { original: data, data_offset, table, entries_at, table_end, types, refs, entries, externals })
    }

    pub fn ids(&self) -> impl Iterator<Item = i64> + '_ {
        self.entries.keys().copied()
    }
    pub fn contains(&self, pid: i64) -> bool {
        self.entries.contains_key(&pid)
    }
    pub fn type_index(&self, pid: i64) -> Result<i32> {
        Ok(self.entries.get(&pid).with_context(|| format!("object {pid} missing"))?.type_index)
    }
    pub fn class_id(&self, pid: i64) -> Result<i32> {
        Ok(self.types[self.type_index(pid)? as usize].class_id)
    }
    pub fn bytes(&self, pid: i64) -> Result<&[u8]> {
        let e = self.entries.get(&pid).with_context(|| format!("object {pid} missing"))?;
        Ok(&self.original[self.data_offset + e.start..self.data_offset + e.start + e.size])
    }
    pub fn tree(&self, type_index: i32) -> Result<&TypeNode> {
        self.types
            .get(type_index as usize)
            .and_then(|t| t.tree.as_ref())
            .context("object type has no type tree")
    }
    pub fn read(&self, pid: i64) -> Result<Value> {
        let tree = self.tree(self.type_index(pid)?)?;
        let data = self.bytes(pid)?;
        let mut r = Cur::new(data);
        let v = read_value(tree, &mut r, self.ctx()).with_context(|| format!("object {pid}"))?;
        ensure!(r.p == data.len(), "object {pid}: {} bytes left after reading", data.len() - r.p);
        Ok(v)
    }
    pub fn write(&self, type_index: i32, value: &Value) -> Result<Vec<u8>> {
        let mut out = Vec::new();
        write_value(self.tree(type_index)?, value, &mut out, self.ctx())?;
        Ok(out)
    }
    fn ctx(&self) -> Ctx<'_> {
        Ctx { refs: &self.refs, in_registry: false }
    }

    /// The file with `objects` (path ID → type index) as its object table;
    /// `changes` are the data of new or modified objects.
    pub fn patched(&self, objects: &BTreeMap<i64, i32>, changes: &BTreeMap<i64, Vec<u8>>) -> Result<Vec<u8>> {
        let mut data = self.original[self.data_offset..].to_vec();
        let mut placed = BTreeMap::new();
        for (pid, payload) in changes {
            data.resize(data.len().div_ceil(16) * 16, 0);
            placed.insert(*pid, (data.len(), payload.len()));
            data.extend(payload);
        }
        let mut meta = self.original[48..self.table].to_vec();
        meta.extend((objects.len() as i32).to_le_bytes());
        meta.resize(meta.len() + (self.entries_at - self.table - 4), 0);
        for (pid, type_index) in objects {
            let (start, size) = match placed.get(pid) {
                Some(p) => *p,
                None => {
                    let e = self.entries.get(pid).with_context(|| format!("object {pid} has no data"))?;
                    (e.start, e.size)
                }
            };
            meta.extend(pid.to_le_bytes());
            meta.extend((start as u64).to_le_bytes());
            meta.extend((size as u32).to_le_bytes());
            meta.extend(type_index.to_le_bytes());
        }
        let meta_end = 48 + u32::from_be_bytes(self.original[20..24].try_into()?) as usize;
        meta.extend(&self.original[self.table_end..meta_end]);
        let data_offset = (48 + meta.len()).div_ceil(16) * 16;
        let mut out = self.original[..48].to_vec();
        out[20..24].copy_from_slice(&(meta.len() as u32).to_be_bytes());
        out[24..32].copy_from_slice(&((data_offset + data.len()) as u64).to_be_bytes());
        out[32..40].copy_from_slice(&(data_offset as u64).to_be_bytes());
        out.extend(meta);
        out.resize(data_offset, 0);
        out.extend(data);
        Ok(out)
    }
}

// ---- UnityFS bundles ------------------------------------------------------------------

pub struct BundleNode {
    pub name: String,
    pub flags: u32,
    pub data: Vec<u8>,
}

pub struct UnityFs {
    version: u32,
    unity_version: String,
    revision: String,
    flags: u32,
    hash: [u8; 16],
    pub nodes: Vec<BundleNode>,
}

fn decompress(data: &[u8], size: usize, flags: u32) -> Result<Vec<u8>> {
    ensure!(size <= 512 * 1024 * 1024, "oversize Unity block");
    match flags & 63 {
        0 => {
            ensure!(data.len() == size, "block length mismatch");
            Ok(data.to_vec())
        }
        2 | 3 => Ok(lz4_flex::block::decompress(data, size)?),
        v => bail!("unsupported bundle compression {v}"),
    }
}

const BLOCK: usize = 0x20000;

impl UnityFs {
    pub fn read(data: &[u8]) -> Result<Self> {
        let mut r = Cur::new(data);
        ensure!(r.cstr()? == "UnityFS", "not a UnityFS bundle");
        let version = r.be_u32()?;
        ensure!((6..=8).contains(&version), "unsupported UnityFS version {version}");
        let unity_version = r.cstr()?;
        let revision = r.cstr()?;
        ensure!(r.be_u64()? as usize == data.len(), "bundle length differs");
        let compressed = r.be_u32()? as usize;
        let uncompressed = r.be_u32()? as usize;
        let flags = r.be_u32()?;
        if version >= 7 {
            r.align(16)?;
        }
        let info = if flags & 0x80 != 0 {
            data.get(data.len().checked_sub(compressed).context("bundle footer")?..).context("bundle footer")?
        } else {
            r.take(compressed)?
        };
        let info = decompress(info, uncompressed, flags)?;
        let mut m = Cur::new(&info);
        let hash = m.arr()?;
        let n = m.be_u32()? as usize;
        ensure!(n < 1_000_000, "too many bundle blocks");
        let mut blocks = Vec::with_capacity(n);
        for _ in 0..n {
            blocks.push((m.be_u32()? as usize, m.be_u32()? as usize, m.be_u16()? as u32));
        }
        let n = m.be_u32()? as usize;
        ensure!(n < 100_000, "too many bundle nodes");
        let mut spans = Vec::with_capacity(n);
        for _ in 0..n {
            spans.push((m.be_u64()? as usize, m.be_u64()? as usize, m.be_u32()?, m.cstr()?));
        }
        if flags & 0x200 != 0 {
            r.align(16)?;
        }
        let mut plain = Vec::with_capacity(blocks.iter().map(|b| b.0).sum());
        for (size, compressed, flags) in blocks {
            plain.extend(decompress(r.take(compressed)?, size, flags)?);
        }
        let nodes = spans
            .into_iter()
            .map(|(offset, size, flags, name)| {
                let data = plain
                    .get(offset..offset.checked_add(size).context("node range")?)
                    .context("invalid bundle node range")?
                    .to_vec();
                Ok(BundleNode { name, flags, data })
            })
            .collect::<Result<_>>()?;
        Ok(Self { version, unity_version, revision, flags, hash, nodes })
    }

    /// The serialized file of the bundle (the node flagged as such).
    pub fn serialized_index(&self) -> Result<usize> {
        let mut it = self.nodes.iter().enumerate().filter(|(_, n)| n.flags & 4 != 0).map(|(i, _)| i);
        let first = it.next().context("bundle has no serialized file")?;
        ensure!(it.next().is_none(), "bundle has several serialized files");
        Ok(first)
    }

    /// Writes the bundle with LZ4 blocks and block info.
    pub fn write(&self) -> Vec<u8> {
        self.write_replacing(usize::MAX, &[])
    }

    /// Writes the bundle with the data of node `index` replaced.
    pub fn write_replacing(&self, index: usize, data: &[u8]) -> Vec<u8> {
        let mut plain = Vec::new();
        let mut spans = Vec::new();
        for (i, n) in self.nodes.iter().enumerate() {
            let d = if i == index { data } else { &n.data };
            spans.push((plain.len(), d.len()));
            plain.extend(d);
        }
        let mut blocks = Vec::new();
        let mut packed = Vec::new();
        for chunk in plain.chunks(BLOCK) {
            let c = lz4_flex::block::compress(chunk);
            blocks.push((chunk.len(), c.len()));
            packed.extend(c);
        }
        let mut info = self.hash.to_vec();
        info.extend((blocks.len() as u32).to_be_bytes());
        for (u, c) in &blocks {
            info.extend((*u as u32).to_be_bytes());
            info.extend((*c as u32).to_be_bytes());
            info.extend(2u16.to_be_bytes());
        }
        info.extend((self.nodes.len() as u32).to_be_bytes());
        for (n, (offset, size)) in self.nodes.iter().zip(&spans) {
            info.extend((*offset as u64).to_be_bytes());
            info.extend((*size as u64).to_be_bytes());
            info.extend(n.flags.to_be_bytes());
            info.extend(n.name.as_bytes());
            info.push(0);
        }
        let compressed_info = lz4_flex::block::compress(&info);
        let flags = (self.flags & !0x3f & !0x80) | 2;
        let mut out = b"UnityFS\0".to_vec();
        out.extend(self.version.to_be_bytes());
        out.extend(self.unity_version.as_bytes());
        out.push(0);
        out.extend(self.revision.as_bytes());
        out.push(0);
        let size_at = out.len();
        out.extend(0u64.to_be_bytes());
        out.extend((compressed_info.len() as u32).to_be_bytes());
        out.extend((info.len() as u32).to_be_bytes());
        out.extend(flags.to_be_bytes());
        if self.version >= 7 {
            out.resize(out.len().div_ceil(16) * 16, 0);
        }
        out.extend(compressed_info);
        if flags & 0x200 != 0 {
            out.resize(out.len().div_ceil(16) * 16, 0);
        }
        out.extend(packed);
        let total = out.len() as u64;
        out[size_at..size_at + 8].copy_from_slice(&total.to_be_bytes());
        out
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    /// Every object of the local game bundles reads and writes back to the
    /// same bytes. Needs `PTCGP_TEST_GAMEFILES` (a folder of plain bundles).
    #[test]
    fn typetree_roundtrip() {
        let Ok(dir) = std::env::var("PTCGP_TEST_GAMEFILES") else { return };
        for entry in std::fs::read_dir(dir).unwrap() {
            let path = entry.unwrap().path();
            if path.extension().and_then(|e| e.to_str()) != Some("bundle") {
                continue;
            }
            let fs = UnityFs::read(&std::fs::read(&path).unwrap()).unwrap();
            let node = fs.serialized_index().unwrap();
            let file = SerializedFile::parse(fs.nodes[node].data.clone()).unwrap();
            let mut count = 0;
            for pid in file.ids().collect::<Vec<_>>() {
                let value = file.read(pid).unwrap_or_else(|e| panic!("{path:?} {pid}: {e:#}"));
                let bytes = file.write(file.type_index(pid).unwrap(), &value).unwrap();
                assert_eq!(bytes, file.bytes(pid).unwrap(), "{path:?} object {pid}");
                count += 1;
            }
            // Unchanged objects: the patched file equals the original bytes
            // up to the alignment of the data section.
            let objects = file.ids().map(|p| (p, file.type_index(p).unwrap())).collect();
            let patched = file.patched(&objects, &BTreeMap::new()).unwrap();
            let again = SerializedFile::parse(patched).unwrap();
            for pid in file.ids() {
                assert_eq!(again.bytes(pid).unwrap(), file.bytes(pid).unwrap());
            }
            let rewritten = UnityFs::read(&fs.write()).unwrap();
            for (a, b) in rewritten.nodes.iter().zip(&fs.nodes) {
                assert_eq!(a.data, b.data);
                assert_eq!(a.name, b.name);
            }
            eprintln!("{path:?}: {count} objects");
        }
    }
}
