//! Generic (Transform-only) AnimationClips: sampling of their curves at the
//! clip's 30 fps frames, and building of new clips from sampled curves.
//!
//! Streamed clip data is a list of frames `(time, count, keys)` where a key
//! `(curve, a, b, c, d)` gives `((a·dt + b)·dt + c)·dt + d` from its time on.
//! The first frame is at -FLT_MAX with every curve and the last one at +inf
//! with no key. Bindings whose components never change are constant curves,
//! as Unity stores them (a binding is entirely streamed or constant).
use super::unity::Value;
use anyhow::{bail, ensure, Context, Result};

pub const FPS: f64 = 30.0;
const EPS: f64 = 2e-5;

pub fn components(attribute: u32) -> Result<usize> {
    Ok(match attribute {
        1 | 3 | 4 => 3,
        2 => 4,
        a => bail!("unsupported clip attribute {a}"),
    })
}

/// One animated property: `values[component][frame]`.
#[derive(Clone, Debug)]
pub struct Binding {
    pub path: u32,
    pub attribute: u32,
    pub values: Vec<Vec<f64>>,
}

pub fn path_hash(path: &str) -> u32 {
    if path.is_empty() {
        0
    } else {
        crc32(path.as_bytes())
    }
}

fn crc32(data: &[u8]) -> u32 {
    let mut c = !0u32;
    for b in data {
        c ^= *b as u32;
        for _ in 0..8 {
            c = if c & 1 != 0 { (c >> 1) ^ 0xedb8_8320 } else { c >> 1 };
        }
    }
    !c
}

/// Frame count of a clip (frame k at k/30 s, the last one at the stop time).
pub fn frame_count(clip: &Value) -> Result<usize> {
    Ok((clip.at("m_MuscleClip.m_StopTime")?.as_f64()? * FPS).round() as usize + 1)
}

/// The clip's bindings sampled at every frame, in binding order.
pub fn sample(clip: &Value) -> Result<Vec<Binding>> {
    let data = clip.at("m_MuscleClip.m_Clip.data")?;
    let words: Vec<u32> = data
        .array_at("m_StreamedClip.data")?
        .iter()
        .map(|v| v.as_i64().map(|x| x as u32))
        .collect::<Result<_>>()?;
    let streamed = data.at("m_StreamedClip.curveCount")?.as_i64()? as usize;
    ensure!(data.at("m_DenseClip.m_CurveCount")?.as_i64()? == 0, "dense clip curves are not supported");
    let constants: Vec<f64> = data.array_at("m_ConstantClip.data")?.iter().map(|v| v.as_f64()).collect::<Result<_>>()?;
    let f = |w: u32| f32::from_bits(w) as f64;
    let mut keys: Vec<Vec<(f64, [f64; 4])>> = vec![Vec::new(); streamed];
    let mut i = 0;
    while i < words.len() {
        let time = f(words[i]);
        let count = *words.get(i + 1).context("streamed clip frame")? as usize;
        i += 2;
        for _ in 0..count {
            let k = words.get(i..i + 5).context("streamed clip key")?;
            let curve = keys.get_mut(k[0] as usize).context("streamed clip curve index")?;
            curve.push((time, [f(k[1]), f(k[2]), f(k[3]), f(k[4])]));
            i += 5;
        }
    }
    let frames = frame_count(clip)?;
    let mut curves = Vec::with_capacity(streamed);
    for ks in &keys {
        ensure!(!ks.is_empty(), "streamed curve without keys");
        let mut j = 0;
        let mut out = Vec::with_capacity(frames);
        for k in 0..frames {
            let t = k as f64 / FPS;
            while j + 1 < ks.len() && ks[j + 1].0 <= t + 1e-6 {
                j += 1;
            }
            let (t0, [a, b, c, d]) = ks[j];
            let dt = if t0 < -1e30 { 0.0 } else { t - t0 };
            out.push(((a * dt + b) * dt + c) * dt + d);
        }
        curves.push(out);
    }
    let mut out = Vec::new();
    let mut index = 0;
    for b in clip.array_at("m_ClipBindingConstant.genericBindings")? {
        ensure!(b.at("typeID")?.as_i64()? == 4, "only Transform curves are supported");
        let attribute = b.at("attribute")?.as_i64()? as u32;
        let mut values = Vec::new();
        for _ in 0..components(attribute)? {
            values.push(if index < streamed {
                curves[index].clone()
            } else {
                vec![*constants.get(index - streamed).context("constant curve")?; frames]
            });
            index += 1;
        }
        out.push(Binding { path: b.at("path")?.as_i64()? as u32, attribute, values });
    }
    ensure!(index == streamed + constants.len(), "clip curve count differs from its bindings");
    Ok(out)
}

/// `(frame, slope)` keys of a piecewise-linear fit of `row` within EPS.
fn linear_keys(row: &[f64], times: &[f64]) -> Vec<(usize, f64)> {
    let n = row.len();
    let mut out: Vec<(usize, f64)> = Vec::new();
    let mut j = 0;
    while j + 1 < n {
        let slope = (row[j + 1] - row[j]) / (times[j + 1] - times[j]);
        let mut k = j + 1;
        while k + 1 < n && (row[j] + slope * (times[k + 1] - times[j]) - row[k + 1]).abs() <= EPS {
            k += 1;
        }
        out.push((j, slope));
        j = k;
    }
    if out.last().is_none_or(|l| l.1 != 0.0) {
        out.push((n - 1, 0.0));
    }
    out
}

/// A clip typed like `template`, named `name`, with `frames` samples per
/// curve.
pub fn build(template: &Value, name: &str, frames: usize, bindings: &[Binding]) -> Result<Value> {
    ensure!(frames >= 2, "a clip needs two frames");
    let times: Vec<f64> = (0..frames).map(|k| (k as f32 / 30.0f32) as f64).collect();
    let mut streamed = Vec::new();
    let mut constant = Vec::new();
    for b in bindings {
        ensure!(b.values.len() == components(b.attribute)?, "binding component count");
        ensure!(b.values.iter().all(|c| c.len() == frames), "binding frame count");
        let varies = b.values.iter().any(|c| c.iter().any(|v| (v - c[0]).abs() > 1e-7));
        if varies { &mut streamed } else { &mut constant }.push(b);
    }
    let s_rows: Vec<&Vec<f64>> = streamed.iter().flat_map(|b| b.values.iter()).collect();
    let c_rows: Vec<&Vec<f64>> = constant.iter().flat_map(|b| b.values.iter()).collect();
    let mut per_frame: std::collections::BTreeMap<usize, Vec<(usize, f64, f64)>> = Default::default();
    for (i, row) in s_rows.iter().enumerate() {
        for (k, slope) in linear_keys(row, &times) {
            per_frame.entry(k).or_default().push((i, slope, row[k]));
        }
    }
    let bits = |v: f64| (v as f32).to_bits();
    let mut words: Vec<u32> = vec![bits(-(f32::MAX as f64)), s_rows.len() as u32];
    for (i, row) in s_rows.iter().enumerate() {
        words.extend([i as u32, 0, 0, 0, bits(row[0])]);
    }
    for (k, keys) in &per_frame {
        words.extend([bits(times[*k]), keys.len() as u32]);
        for (i, slope, value) in keys {
            words.extend([*i as u32, 0, 0, bits(*slope), bits(*value)]);
        }
    }
    words.extend([f32::INFINITY.to_bits(), 0]);

    let mut t = template.clone();
    t.set("m_Name", Value::str(name))?;
    let template_binding = template
        .array_at("m_ClipBindingConstant.genericBindings")?
        .first()
        .context("template clip has no binding")?
        .clone();
    let mc = t.at_mut("m_MuscleClip")?;
    let clip = mc.at_mut("m_Clip.data")?;
    clip.set("m_StreamedClip.data", Value::Array(words.iter().map(|w| Value::U32(*w)).collect()))?;
    clip.set("m_StreamedClip.curveCount", Value::U32(s_rows.len() as u32))?;
    if clip.at("m_StreamedClip").is_ok_and(|s| s.has("discreteCurveCount")) {
        clip.set("m_StreamedClip.discreteCurveCount", Value::U32(0))?;
    }
    clip.set("m_DenseClip.m_FrameCount", Value::I32(frames as i32 + 1))?;
    clip.set("m_DenseClip.m_CurveCount", Value::U32(0))?;
    clip.set("m_DenseClip.m_SampleRate", Value::F32(30.0))?;
    clip.set("m_DenseClip.m_BeginTime", Value::F32(0.0))?;
    clip.set("m_DenseClip.m_SampleArray", Value::Array(Vec::new()))?;
    clip.set("m_ConstantClip.data", Value::Array(c_rows.iter().map(|r| Value::F32(r[0] as f32)).collect()))?;
    mc.set("m_StartTime", Value::F32(0.0))?;
    mc.set("m_StopTime", Value::F32(times[frames - 1] as f32))?;
    let delta = |start: f64, stop: f64| {
        Value::Struct(vec![("m_Start".into(), Value::F32(start as f32)), ("m_Stop".into(), Value::F32(stop as f32))])
    };
    mc.set(
        "m_ValueArrayDelta",
        Value::Array(s_rows.iter().chain(&c_rows).map(|r| delta(r[0], r[frames - 1])).collect()),
    )?;
    mc.set("m_ValueArrayReferencePose", Value::Array(Vec::new()))?;
    let mut generic = Vec::new();
    for b in streamed.iter().chain(&constant) {
        let mut v = template_binding.clone();
        v.set("path", Value::U32(b.path))?;
        v.set("attribute", Value::U32(b.attribute))?;
        v.set("script", Value::new_pptr(0, 0))?;
        v.set("typeID", Value::I32(4))?;
        for flag in ["customType", "isPPtrCurve", "isIntCurve", "isSerializeReferenceCurve"] {
            if v.has(flag) {
                v.set(flag, Value::U8(0))?;
            }
        }
        generic.push(v);
    }
    t.set("m_ClipBindingConstant.genericBindings", Value::Array(generic))?;
    t.set("m_ClipBindingConstant.pptrCurveMapping", Value::Array(Vec::new()))?;
    let curves = s_rows.len() + c_rows.len();
    t.set(
        "m_MuscleClipSize",
        Value::U32((4 * words.len() + 4 * c_rows.len() + 8 * curves + 2528) as u32),
    )?;
    Ok(t)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn crc_of_paths() {
        assert_eq!(crc32(b"123456789"), 0xcbf4_3926);
    }

    #[test]
    fn linear_keys_fit() {
        let times: Vec<f64> = (0..10).map(|k| k as f64 / 30.0).collect();
        let row: Vec<f64> = (0..10).map(|k| if k < 5 { k as f64 } else { 4.0 }).collect();
        let keys = linear_keys(&row, &times);
        assert_eq!(keys.len(), 2);
        assert_eq!(keys[0].0, 0);
        assert_eq!(keys[1], (4, 0.0));
    }

    /// Clips rebuilt from their samples give the same samples.
    #[test]
    fn clip_roundtrip() {
        let Ok(dir) = std::env::var("PTCGP_TEST_GAMEFILES") else { return };
        let path = std::path::Path::new(&dir).join("CAB-f6633300d5e373f493b221613bf63531.bundle");
        let Ok(bytes) = std::fs::read(path) else { return };
        let asset = super::super::asset::Asset::open(&bytes, 1).unwrap();
        for name in ["C_PackOpen_10_Column_appear", "C_PackOpen_10_Column_slide"] {
            let pid = asset.named("AnimationClip", name).unwrap();
            let clip = asset.get(pid).unwrap();
            let frames = frame_count(clip).unwrap();
            let original = sample(clip).unwrap();
            let rebuilt = build(clip, name, frames, &original).unwrap();
            let again = sample(&rebuilt).unwrap();
            let mut by_key = std::collections::HashMap::new();
            for b in &again {
                by_key.insert((b.path, b.attribute), b);
            }
            for b in &original {
                let c = by_key[&(b.path, b.attribute)];
                for (x, y) in b.values.iter().zip(&c.values) {
                    for (u, v) in x.iter().zip(y) {
                        assert!((u - v).abs() < 5e-5, "{name}: {u} vs {v}");
                    }
                }
            }
        }
    }
}
