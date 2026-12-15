//! "Giant openings": more cards per pack and more packs per opening.
//!
//! - Cards: the shot views get one more card view (and card animation track)
//!   per extra card; `PackMaster.StandardNumCards` = 0 so that the extra
//!   cards do not play the rare-card animation.
//! - Packs: the multi view gets one more pack (view, opening timeline,
//!   placement and swipe tracks) per extra pack up to the largest chosen
//!   count, and one opening timeline per chosen count. The column clips get
//!   curves for the new packs and a slide clip per chosen count.
//!
//! The opening plays the tracks whose name *contains* `Track<count>`, so a
//! count is playable only if no other generated count starts with its
//! digits: chosen counts must not start with "10" (the official 10) nor be a
//! prefix of each other, and the official counts they shadow are refused by
//! the server (the allowed counts are returned as constraints).
use super::asset::{expect, pptr, Asset};
use super::clips::{self, path_hash, Binding};
use super::master::{self, Master};
use super::unity::Value;
use super::Workspace;
use anyhow::{ensure, Context, Result};
use serde::Deserialize;
use serde_json::{json, Value as Json};
use std::collections::{BTreeSet, HashMap, HashSet};

const MULTI: &str = "Common/Feature/PackOpen/Prefabs/PackOpenMultiShotView.prefab_bundles";
const SINGLE: &str = "Common/Feature/PackOpen/Prefabs/PackOpenSingleShotView.prefab_bundles";
const MOTION: &str = "ab_Motion_bundles";
const MASTER_FILE: &str = "MasterMemory.bytes";
/// Sanity bound only: the game shows as many cards as the build adds.
pub const MAX_CARDS: usize = 9999;
const BASE_PACKS: usize = 10;
const SEED: u64 = 0x5054_4347;

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct Settings {
    #[serde(default)]
    cards: usize,
    #[serde(default)]
    pack_counts: Vec<usize>,
}

/// Counts of the generated opening timelines.
fn generated(chosen: &BTreeSet<usize>) -> BTreeSet<usize> {
    (1..=BASE_PACKS).chain(chosen.iter().copied()).collect()
}

/// Counts that open correctly: no other generated count starts with their
/// digits (1 is always allowed: it uses the single view).
pub fn allowed(generated: &BTreeSet<usize>) -> Vec<usize> {
    generated
        .iter()
        .copied()
        .filter(|c| {
            *c == 1 || {
                let p = c.to_string();
                !generated.iter().any(|g| g != c && g.to_string().starts_with(&p))
            }
        })
        .collect()
}

fn validate(s: &Settings) -> Result<BTreeSet<usize>> {
    ensure!(s.cards == 0 || (1..=MAX_CARDS).contains(&s.cards), "cards per pack: 1 to {MAX_CARDS}");
    let chosen: BTreeSet<usize> = s.pack_counts.iter().copied().collect();
    for c in &chosen {
        ensure!(*c > BASE_PACKS, "pack count {c}: counts up to {BASE_PACKS} already exist");
        ensure!(*c <= 9999, "pack count {c} is too large");
        ensure!(!c.to_string().starts_with("10"), "pack count {c} would break the official 10-pack opening");
        for d in &chosen {
            ensure!(c == d || !d.to_string().starts_with(&c.to_string()), "pack counts {c} and {d} cannot be used together");
        }
    }
    Ok(chosen)
}

pub fn apply(ws: &mut Workspace, settings: &Json) -> Result<Json> {
    let s: Settings = serde_json::from_value(settings.clone()).context("settings")?;
    let chosen = validate(&s)?;
    let mut max_cards = 0;
    if s.cards > 0 {
        let mut single = Asset::open(&ws.asset(SINGLE)?, SEED)?;
        let base = extend_cards(&mut single, s.cards)?;
        if s.cards > base {
            single.preload_new_objects(&[])?;
            ws.set_asset(SINGLE, single.save()?);
            let mut m = Master::parse(ws.master(MASTER_FILE)?)?;
            let mut rows = m.table("PackMaster")?;
            master::set_int_field(&mut rows, "StandardNumCards", |v| (v > 0).then_some(0))?;
            m.set_table("PackMaster", &rows)?;
            ws.set_master(MASTER_FILE, m.bytes().to_vec());
        }
        max_cards = s.cards.max(base);
    }
    let mut multi = Asset::open(&ws.asset(MULTI)?, SEED ^ 1)?;
    if s.cards > 0 {
        extend_cards(&mut multi, s.cards)?;
    }
    let mut extra = Vec::new();
    if let Some(&largest) = chosen.last() {
        let mut motion = Asset::open(&ws.asset(MOTION)?, SEED ^ 2)?;
        let slides = extend_motion(&mut motion, largest, &chosen)?;
        ws.set_asset(MOTION, motion.save()?);
        extra = extend_packs(&mut multi, largest, &chosen, &slides)?;
    }
    if !multi.new_objects.is_empty() {
        multi.preload_new_objects(&extra)?;
        ws.set_asset(MULTI, multi.save()?);
    }
    Ok(json!({
        "maxCards": max_cards,
        "packCounts": allowed(&generated(&chosen)),
    }))
}

fn set_vec3(v: &mut Value, field: &str, xyz: [f64; 3]) -> Result<()> {
    for (c, x) in ["x", "y", "z"].iter().zip(xyz) {
        v.set(&format!("{field}.{c}"), Value::F32(x as f32))?;
    }
    Ok(())
}
fn set_identity(v: &mut Value, field: &str) -> Result<()> {
    for (c, x) in ["x", "y", "z", "w"].iter().zip([0.0, 0.0, 0.0, 1.0]) {
        v.set(&format!("{field}.{c}"), Value::F32(x))?;
    }
    Ok(())
}
fn rename(v: &mut Value, name: &str) -> Result<()> {
    v.set("m_Name", Value::str(name))
}
fn insert_after(list: &mut Vec<Value>, after: i64, new: i64) -> Result<()> {
    let at = list
        .iter()
        .position(|p| p.local().ok() == Some(after))
        .context("list entry missing")?;
    list.insert(at + 1, pptr(new));
    Ok(())
}
fn is_track(v: &Value) -> bool {
    v.has("m_Clips")
}

/// Adds card views up to `target`; returns the original count.
fn extend_cards(a: &mut Asset, target: usize) -> Result<usize> {
    let holder = a.with_field("_cardViews").map_err(|e| anyhow::anyhow!("game structure changed: {e}"))?;
    let views: Vec<i64> = a.get(holder)?.array_at("_cardViews")?.iter().map(|v| v.local()).collect::<Result<_>>()?;
    let count = views.len();
    expect(count >= 2, "card views")?;
    if target <= count {
        return Ok(count);
    }
    let original: Vec<i64> = a.ids().collect();
    let last_go = a.gameobject_of(views[count - 1])?;
    let last_tr = a.transform(last_go)?;
    let prev_tr = a.transform(a.gameobject_of(views[count - 2])?)?;
    let parent_tr = a.get(last_tr)?.local_at("m_Father")?;
    let z = |a: &Asset, t: i64| a.get(t).and_then(|v| v.at("m_LocalPosition.z")?.as_f64());
    let step = z(a, last_tr)? - z(a, prev_tr)?;
    let members = a.subtree(last_go)?;
    for index in count + 1..=target {
        let map = a.clone_group(&members, &HashMap::new(), |_, m, v| {
            if m == last_go {
                rename(v, &format!("PackOpenCardView{index}"))?;
            }
            if m == last_tr {
                let z = v.at("m_LocalPosition.z")?.as_f64()? + step * (index - count) as f64;
                v.set("m_LocalPosition.z", Value::F32(z as f32))?;
            }
            Ok(())
        })?;
        a.edit(parent_tr)?.array_at_mut("m_Children")?.push(pptr(map[&last_tr]));
        a.edit(holder)?.array_at_mut("_cardViews")?.push(pptr(map[&views[count - 1]]));
    }
    // Every timeline animating the last card gets a track per new card.
    let template_name = format!("CardWithGapAnimation{count}");
    let mut timelines = 0;
    for pid in original {
        let Some(tracks) = a.get(pid)?.get("m_Tracks") else { continue };
        let tracks: Vec<i64> = tracks.as_array()?.iter().map(|t| t.local()).collect::<Result<_>>()?;
        let Some(template) = tracks.iter().copied().find(|t| a.name(*t) == Some(&template_name)) else { continue };
        let mut group = vec![template];
        for c in a.get(template)?.array_at("m_Clips")? {
            let asset = c.local_at("m_Asset")?;
            if asset != 0 {
                group.push(asset);
            }
        }
        let mut position = tracks.iter().position(|t| *t == template).unwrap();
        for index in count + 1..=target {
            let map = a.clone_group(&group, &HashMap::new(), |_, m, v| {
                if m == template {
                    rename(v, &format!("CardWithGapAnimation{index}"))?;
                }
                Ok(())
            })?;
            position += 1;
            a.edit(pid)?.array_at_mut("m_Tracks")?.insert(position, pptr(map[&template]));
        }
        timelines += 1;
    }
    expect(timelines > 0, "card animation tracks")?;
    Ok(count)
}

// ---- packs --------------------------------------------------------------------------

const STEP: f64 = 0.2;

fn rest(i: usize) -> [f64; 3] {
    [0.0, 0.025 * (i as f64 - 1.0), 2.3 - 0.1 * (i as f64 - 1.0)]
}

struct Exposed {
    used: HashSet<i64>,
}
impl Exposed {
    fn new(a: &Asset) -> Result<Self> {
        let mut used = HashSet::new();
        for pid in a.ids().collect::<Vec<_>>() {
            if a.kind(pid) == "PlayableDirector" {
                for r in a.get(pid)?.array_at("m_ExposedReferences.m_References")? {
                    if let Ok(n) = r.pair()?.0.as_str()?.parse::<i64>() {
                        used.insert(n);
                    }
                }
            }
        }
        Ok(Self { used })
    }
    fn name(&mut self, a: &mut Asset) -> String {
        loop {
            let v = a.rng.next() as i32 as i64;
            if self.used.insert(v) {
                return v.to_string();
            }
        }
    }
}

fn add_exposed(a: &mut Asset, director: i64, name: &str, target: i64) -> Result<()> {
    let refs = a.edit(director)?.array_at_mut("m_ExposedReferences.m_References")?;
    let mut entry = refs.last().context("director without exposed references")?.clone();
    *entry.pair_mut()? = (Value::str(name), pptr(target));
    refs.push(entry);
    let key = |v: &Value| v.pair().ok().and_then(|p| p.0.as_str().ok()?.parse::<i64>().ok()).unwrap_or(0);
    refs.sort_by_key(key);
    Ok(())
}

fn set_exposed_name(v: &mut Value, name: &str) -> Result<()> {
    v.set("sourceGameObject.exposedName", Value::str(name))
}

fn first_clip(v: &mut Value) -> Result<&mut Value> {
    v.array_at_mut("m_Clips")?.first_mut().context("track without clip")
}

/// Adds packs up to `largest` and an opening timeline per chosen count.
/// Returns the external references (slide clips) to preload.
fn extend_packs(a: &mut Asset, largest: usize, chosen: &BTreeSet<usize>, slides: &HashMap<usize, (i64, f64)>) -> Result<Vec<Value>> {
    let structure = |e: anyhow::Error| anyhow::anyhow!("game structure changed: {e:#}");
    let shot = a.with_field("_packViews").map_err(structure)?;
    let opening_view = a.with_field("_packTimelineViews").map_err(structure)?;
    expect(a.get(shot)?.array_at("_packViews")?.len() == BASE_PACKS, "10 pack views")?;
    expect(a.get(opening_view)?.array_at("_packTimelineViews")?.len() == BASE_PACKS, "10 pack timelines")?;
    let lookup = || -> Result<_> {
        let column_tr = a.transform(a.gameobject("PackOpenMultiColumnView")?)?;
        let opening_go = a.gameobject("FrontOpeningTimeline")?;
        let opening_tr = a.transform(opening_go)?;
        let timelines_tr = a.transform(a.gameobject("FrontOpeningTimelines")?)?;
        let placement_dir = a.component(a.gameobject("PlacementTimeline")?, "PlayableDirector")?;
        let main_dir = a.component(opening_go, "PlayableDirector")?;
        let placement_tl = a.get(placement_dir)?.local_at("m_PlayableAsset")?;
        let main_tl = a.get(main_dir)?.local_at("m_PlayableAsset")?;
        let swipe_tl = a.named("MonoBehaviour", "PackOpenMultiFrontPackSwipeTimeline")?;
        let tl10 = a.named("MonoBehaviour", "PackOpenMultiFrontOpeningTimeline10")?;
        let dir10_go = a.gameobject("10")?;
        let pack10_go = a.gameobject("Pack10")?;
        let packtl10_go = a.gameobject("FrontOpeningPackTimeline10")?;
        let track10 = a.track(main_tl, "Track10")?;
        Ok((column_tr, opening_tr, timelines_tr, placement_dir, main_dir, placement_tl, main_tl, swipe_tl, tl10, dir10_go, pack10_go, packtl10_go, track10))
    };
    let (column_tr, opening_tr, timelines_tr, placement_dir, main_dir, placement_tl, main_tl, swipe_tl, tl10, dir10_go, pack10_go, packtl10_go, track10) =
        lookup().map_err(structure)?;
    let mut exposed = Exposed::new(a)?;
    let mut pack_go: HashMap<usize, i64> = HashMap::new();
    let mut packtl_go: HashMap<usize, i64> = HashMap::new();

    // ---- per pack
    let pack_members = a.subtree(pack10_go)?;
    let pack10_tr = a.transform(pack10_go)?;
    let offset_go = pack_members
        .iter()
        .copied()
        .find(|m| a.kind(*m) == "GameObject" && a.name(*m) == Some("PackOffset"))
        .context("game structure changed: PackOffset")?;
    let offset_tr = a.transform(offset_go)?;
    let pack10_view = a.component(pack10_go, "MonoBehaviour")?;
    let packtl_members = a.subtree(packtl10_go)?;
    let packtl10_tr = a.transform(packtl10_go)?;
    let packtl10_view = a.component(packtl10_go, "MonoBehaviour")?;
    for k in BASE_PACKS + 1..=largest {
        let map = a.clone_group(&pack_members, &HashMap::new(), |_, m, v| {
            if m == pack10_go {
                rename(v, &format!("Pack{k}"))?;
            }
            if m == pack10_tr {
                set_vec3(v, "m_LocalPosition", [0.0; 3])?;
                set_identity(v, "m_LocalRotation")?;
            }
            if m == offset_tr {
                set_vec3(v, "m_LocalPosition", rest(k))?;
                set_identity(v, "m_LocalRotation")?;
            }
            Ok(())
        })?;
        pack_go.insert(k, map[&pack10_go]);
        a.edit(column_tr)?.array_at_mut("m_Children")?.push(pptr(map[&pack10_tr]));
        a.edit(shot)?.array_at_mut("_packViews")?.push(pptr(map[&pack10_view]));

        let map = a.clone_group(&packtl_members, &HashMap::new(), |_, m, v| {
            if m == packtl10_go {
                rename(v, &format!("FrontOpeningPackTimeline{k}"))?;
            }
            Ok(())
        })?;
        packtl_go.insert(k, map[&packtl10_go]);
        a.edit(opening_tr)?.array_at_mut("m_Children")?.push(pptr(map[&packtl10_tr]));
        a.edit(opening_view)?.array_at_mut("_packTimelineViews")?.push(pptr(map[&packtl10_view]));

        // Placement: activation and reflection fade of the new pack.
        let act = a.track(placement_tl, &format!("Activation Track ({})", k - 2)).map_err(structure)?;
        let group = a.track_group(act)?;
        let map = a.clone_group(&group, &HashMap::new(), |_, _, v| {
            if is_track(v) {
                rename(v, &format!("Activation Track ({})", k - 1))?;
            }
            Ok(())
        })?;
        insert_after(a.edit(placement_tl)?.array_at_mut("m_Tracks")?, act, map[&act])?;
        let bindings = a.edit(placement_dir)?.array_at_mut("m_SceneBindings")?;
        let mut binding = bindings.last().context("placement without bindings")?.clone();
        binding.set("key", pptr(map[&act]))?;
        binding.set("value", pptr(pack_go[&k]))?;
        bindings.push(binding);
        let fade = a.track(placement_tl, &format!("PackReflectionFadeOutAnimation{}", k - 1)).map_err(structure)?;
        let group = a.track_group(fade)?;
        let map = a.clone_group(&group, &HashMap::new(), |_, _, v| {
            if is_track(v) {
                rename(v, &format!("PackReflectionFadeOutAnimation{k}"))?;
            }
            Ok(())
        })?;
        insert_after(a.edit(placement_tl)?.array_at_mut("m_Tracks")?, fade, map[&fade])?;

        // Swipe animations, left then right.
        for side in ["L", "R"] {
            let prev = a.track(swipe_tl, &format!("PackSwipeAnimation{}_{side}", k - 1)).map_err(structure)?;
            let group = a.track_group(prev)?;
            let map = a.clone_group(&group, &HashMap::new(), |_, _, v| {
                if is_track(v) {
                    rename(v, &format!("PackSwipeAnimation{k}_{side}"))?;
                }
                Ok(())
            })?;
            let after = if side == "L" {
                a.track(swipe_tl, &format!("PackSwipeAnimation{}_R", k - 1))?
            } else {
                a.track(swipe_tl, &format!("PackSwipeAnimation{k}_L"))?
            };
            insert_after(a.edit(swipe_tl)?.array_at_mut("m_Tracks")?, after, map[&prev])?;
        }
    }

    // ---- per chosen count
    let mut extra = Vec::new();
    let dir10 = a.component(dir10_go, "PlayableDirector")?;
    let dir10_tr = a.transform(dir10_go)?;
    let dir_members = a.subtree(dir10_go)?;
    let tl_group = a.timeline_group(tl10)?;
    for &n in chosen {
        let tlmap = a.clone_group(&tl_group, &HashMap::new(), |_, m, v| {
            if m == tl10 {
                rename(v, &format!("PackOpenMultiFrontOpeningTimeline{n}"))?;
            }
            Ok(())
        })?;
        let tl = tlmap[&tl10];
        let shift = STEP * (n - BASE_PACKS) as f64;
        let card = a.track(tl, "CardControlTrack").map_err(structure)?;
        let camera = a.track(tl, "Animation Track (3)").map_err(structure)?;
        for t in [card, camera] {
            let clip = first_clip(a.edit(t)?)?;
            let start = clip.at("m_Start")?.as_f64()? + shift;
            clip.set("m_Start", Value::F64(start))?;
        }
        let &(slide, duration) = slides.get(&n).context("slide clip missing")?;
        let column = a.track(tl, "Animation Track").map_err(structure)?;
        let asset = a.get(column)?.array_at("m_Clips")?.first().context("column clip")?.local_at("m_Asset")?;
        let mut ext = a.get(asset)?.at("m_Clip")?.clone();
        expect(ext.pptr()?.0 != 0, "column clip in the motion bundle")?;
        ext.set("m_PathID", Value::I64(slide))?;
        a.edit(asset)?.set("m_Clip", ext.clone())?;
        extra.push(ext);
        let clip = first_clip(a.edit(column)?)?;
        clip.set("m_Duration", Value::F64(duration))?;
        clip.set("m_DisplayName", Value::str(&format!("C_PackOpenMulti_{n}_Column_slide")))?;

        let dmap = a.clone_group(&dir_members, &tlmap, |_, m, v| {
            if m == dir10_go {
                rename(v, &n.to_string())?;
            }
            Ok(())
        })?;
        let director = dmap[&dir10];
        a.edit(timelines_tr)?.array_at_mut("m_Children")?.push(pptr(dmap[&dir10_tr]));

        let src = a.track(tl, "PackControlTrack10").map_err(structure)?;
        let src_group = a.track_group(src)?;
        let mut prev = src;
        for k in BASE_PACKS + 1..=n {
            let name = exposed.name(a);
            let map = a.clone_group(&src_group, &HashMap::new(), |_, _, v| {
                if is_track(v) {
                    rename(v, &format!("PackControlTrack{k}"))?;
                    let start = (STEP * (k - 1) as f64 * 1e6).round() / 1e6;
                    first_clip(v)?.set("m_Start", Value::F64(start))?;
                } else if v.has("sourceGameObject") {
                    set_exposed_name(v, &name)?;
                }
                Ok(())
            })?;
            insert_after(a.edit(tl)?.array_at_mut("m_Tracks")?, prev, map[&src])?;
            prev = map[&src];
            add_exposed(a, director, &name, packtl_go[&k])?;
        }

        let name = exposed.name(a);
        let total = {
            let clip = a.get(card)?.array_at("m_Clips")?.first().context("card clip")?;
            clip.at("m_Start")?.as_f64()? + clip.at("m_Duration")?.as_f64()?
        };
        let group = a.track_group(track10)?;
        let map = a.clone_group(&group, &HashMap::new(), |_, _, v| {
            if is_track(v) {
                rename(v, &format!("Track{n}"))?;
                first_clip(v)?.set("m_Duration", Value::F64(total))?;
            } else if v.has("sourceGameObject") {
                set_exposed_name(v, &name)?;
            }
            Ok(())
        })?;
        a.edit(main_tl)?.array_at_mut("m_Tracks")?.insert(0, pptr(map[&track10]));
        add_exposed(a, main_dir, &name, dmap[&dir10_go])?;
    }
    Ok(extra)
}

// ---- column clips -------------------------------------------------------------------

fn binding<'a>(clip: &'a [Binding], path: &str, attribute: u32) -> Result<&'a Binding> {
    let h = path_hash(path);
    clip.iter()
        .find(|b| b.path == h && b.attribute == attribute)
        .with_context(|| format!("game structure changed: column clip curve {path}"))
}

type Curve = Vec<[f64; 3]>;

fn vec3(b: &Binding) -> Curve {
    (0..b.values[0].len()).map(|k| [b.values[0][k], b.values[1][k], b.values[2][k]]).collect()
}
fn hold(c: &Curve, k: isize) -> [f64; 3] {
    c[k.clamp(0, c.len() as isize - 1) as usize]
}
fn add(a: [f64; 3], b: [f64; 3]) -> [f64; 3] {
    [a[0] + b[0], a[1] + b[1], a[2] + b[2]]
}
fn sub(a: [f64; 3], b: [f64; 3]) -> [f64; 3] {
    [a[0] - b[0], a[1] - b[1], a[2] - b[2]]
}
fn pos(path: &str, c: &Curve) -> Binding {
    Binding { path: path_hash(path), attribute: 1, values: (0..3).map(|i| c.iter().map(|v| v[i]).collect()).collect() }
}
fn still(path: &str, attribute: u32, value: &[f64], frames: usize) -> Binding {
    Binding { path: path_hash(path), attribute, values: value.iter().map(|v| vec![*v; frames]).collect() }
}

/// Curves of the new packs in the appear clip and a slide clip per chosen
/// count. Returns `count → (clip path ID, duration)`.
fn extend_motion(a: &mut Asset, largest: usize, chosen: &BTreeSet<usize>) -> Result<HashMap<usize, (i64, f64)>> {
    let structure = |e: anyhow::Error| anyhow::anyhow!("game structure changed: {e:#}");
    let appear = a.named("AnimationClip", "C_PackOpen_10_Column_appear").map_err(structure)?;
    let slide = a.named("AnimationClip", "C_PackOpen_10_Column_slide").map_err(structure)?;

    // Appear: the new packs rest at y = 0 behind Pack10 while the first packs
    // land, then rise to their stacked height together with the others.
    let clip = a.get(appear)?.clone();
    let frames = clips::frame_count(&clip)?;
    let mut bindings = clips::sample(&clip)?;
    let y10 = binding(&bindings, "Pack10/PackOffset", 1)?.values[1].clone();
    let rise: Vec<f64> = (0..frames).map(|k| if k >= 30 { y10[k] / 0.225 } else { 0.0 }).collect();
    for k in BASE_PACKS + 1..=largest {
        let r = rest(k);
        let offset = format!("Pack{k}/PackOffset");
        let pack = format!("Pack{k}");
        let curve: Curve = (0..frames).map(|f| [0.0, r[1] * rise[f], r[2]]).collect();
        bindings.push(pos(&offset, &curve));
        bindings.push(still(&pack, 1, &[0.0; 3], frames));
        bindings.push(still(&pack, 2, &[0.0, 0.0, 0.0, 1.0], frames));
        bindings.push(still(&offset, 2, &[0.0, 0.0, 0.0, 1.0], frames));
    }
    let name = clip.name().unwrap_or_default().to_owned();
    *a.edit(appear)? = clips::build(&clip, &name, frames, &bindings)?;

    // Slide: the 10-pack slide with the extra packs inserted in its regular
    // part, each leaving 0.2 s after the previous one; the column moves 0.1
    // forward per pack and the last three packs replay the end of the 10-pack
    // clip, so that the last pack still ends at the front.
    let template = a.get(slide)?.clone();
    let f10 = clips::frame_count(&template)?;
    let sl = clips::sample(&template)?;
    let root10 = vec3(binding(&sl, "", 1)?);
    let p10: Vec<Curve> = (1..=BASE_PACKS)
        .map(|i| Ok(vec3(binding(&sl, &format!("Pack{i}/PackOffset"), 1)?)))
        .collect::<Result<_>>()?;
    let c10: Vec<Curve> = p10.iter().map(|p| p.iter().zip(&root10).map(|(a, b)| add(*a, *b)).collect()).collect();
    const STEP: usize = 6;
    const TA: usize = 37;
    const START7: usize = 35;
    expect(f10 > TA + 1, "10-pack slide length")?;
    let mut out = HashMap::new();
    for &n in chosen {
        let extra = n - BASE_PACKS;
        let d = STEP * extra;
        let frames = f10 + d;
        // The column goes down one stack step (0.025) per pack, so that every
        // pack reaches the front at the same height. (The 10-pack clip goes
        // down less and lowers its last packs on their own instead; packs
        // inserted with its slope would start their fall ever higher, closer
        // to the camera.)
        let sy = -0.025 / STEP as f64;
        let root: Curve = (0..frames)
            .map(|k| {
                if k <= TA {
                    root10[k]
                } else if k <= TA + d {
                    add(root10[TA], [0.0, (k - TA) as f64 * sy, (k - TA) as f64 * 0.1 / STEP as f64])
                } else {
                    add(hold(&root10, (k - d) as isize), [0.0, sy * d as f64, 0.1 * extra as f64])
                }
            })
            .collect();
        let mut packs: Vec<Curve> = Vec::with_capacity(n);
        for c in c10.iter().take(7) {
            packs.push((0..frames).map(|k| sub(hold(c, k as isize), root[k])).collect());
        }
        let d7: Curve = (0..frames).map(|k| sub(hold(&c10[6], (START7 + k) as isize), c10[6][START7])).collect();
        for e in 1..=extra {
            let (i, s) = (7 + e, START7 + STEP * e);
            packs.push(
                (0..frames)
                    .map(|k| {
                        let c = if k <= s { add(root[k], rest(i)) } else { add(add(root[s], rest(i)), d7[k - s]) };
                        sub(c, root[k])
                    })
                    .collect(),
            );
        }
        for j in 8..=BASE_PACKS {
            let i = j + extra;
            let pj = &p10[j - 1];
            let (y0, y1) = (pj[0][1], pj[pj.len() - 1][1]);
            let corr = -(sy * d as f64 + 0.025 * extra as f64);
            let shift = sub(rest(i), rest(j));
            packs.push(
                (0..frames)
                    .map(|k| {
                        let v = hold(pj, k as isize - d as isize);
                        let ramp = ((y0 - v[1]) / (y0 - y1)).clamp(0.0, 1.0);
                        add(add(v, shift), [0.0, corr * ramp, 0.0])
                    })
                    .collect(),
            );
        }
        let end = add(root[frames - 1], packs[n - 1][frames - 1]);
        ensure!((end[1]).abs() < 2e-3 && (end[2] - 2.3).abs() < 2e-3, "slide {n}: last pack ends at {end:?}");
        let mut b = vec![pos("", &root)];
        for (i, c) in packs.iter().enumerate() {
            b.push(pos(&format!("Pack{}/PackOffset", i + 1), c));
        }
        for i in 1..=n {
            b.push(still(&format!("Pack{i}"), 1, &[0.0; 3], frames));
        }
        b.push(still("", 2, &[0.0, 0.0, 0.0, 1.0], frames));
        for i in 1..=n {
            b.push(still(&format!("Pack{i}"), 2, &[0.0, 0.0, 0.0, 1.0], frames));
            b.push(still(&format!("Pack{i}/PackOffset"), 2, &[0.0, 0.0, 0.0, 1.0], frames));
        }
        let clip = clips::build(&template, &format!("C_PackOpenMulti_{n}_Column_slide"), frames, &b)?;
        let pid = a.add(slide, clip)?;
        out.insert(n, (pid, (frames - 1) as f64 / 30.0));
    }
    Ok(out)
}

#[cfg(test)]
mod tests {
    use super::*;

    fn set(v: &[usize]) -> BTreeSet<usize> {
        v.iter().copied().collect()
    }

    #[test]
    fn counts() {
        assert_eq!(allowed(&generated(&set(&[]))), (1..=10).collect::<Vec<_>>());
        assert_eq!(allowed(&generated(&set(&[15, 25]))), vec![1, 3, 4, 5, 6, 7, 8, 9, 10, 15, 25]);
        assert_eq!(allowed(&generated(&set(&[150]))), vec![1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 150]);
        let ok = |c: &[usize]| validate(&Settings { cards: 20, pack_counts: c.to_vec() }).is_ok();
        assert!(ok(&[15, 150 - 100, 99]));
        assert!(!ok(&[15, 150]));
        assert!(!ok(&[100]));
        assert!(!ok(&[1050]));
        assert!(!ok(&[10]));
        assert!(ok(&[110, 2000]));
        assert!(validate(&Settings { cards: 500, pack_counts: vec![] }).is_ok());
        assert!(validate(&Settings { cards: 10_000, pack_counts: vec![] }).is_err());
    }

    /// Card counts are not limited: a few hundred cards per pack still build.
    #[test]
    fn many_cards() {
        let Ok(dir) = std::env::var("PTCGP_TEST_GAMEFILES") else { return };
        let Ok(single) = std::fs::read(std::path::Path::new(&dir).join("single.bundle")) else { return };
        let mut s = Asset::open(&single, SEED).unwrap();
        extend_cards(&mut s, 300).unwrap();
        s.preload_new_objects(&[]).unwrap();
        let out = s.save().unwrap();
        let s = Asset::open(&out, 0).unwrap();
        assert_eq!(s.get(s.with_field("_cardViews").unwrap()).unwrap().array_at("_cardViews").unwrap().len(), 300);
    }

    /// Builds the modified bundles from the local game files and checks that
    /// they read back with the expected objects.
    #[test]
    fn build_from_game_files() {
        let Ok(dir) = std::env::var("PTCGP_TEST_GAMEFILES") else { return };
        let dir = std::path::Path::new(&dir);
        let read = |n: &str| std::fs::read(dir.join(n));
        let (Ok(multi), Ok(single), Ok(motion)) = (read("multi.bundle"), read("single.bundle"), read("CAB-f6633300d5e373f493b221613bf63531.bundle")) else {
            return;
        };
        let chosen = set(&[15, 32]);
        let mut m = Asset::open(&motion, SEED ^ 2).unwrap();
        let slides = extend_motion(&mut m, 32, &chosen).unwrap();
        let motion_out = m.save().unwrap();
        let mut a = Asset::open(&multi, SEED ^ 1).unwrap();
        assert_eq!(extend_cards(&mut a, 20).unwrap(), 11);
        let extra = extend_packs(&mut a, 32, &chosen, &slides).unwrap();
        a.preload_new_objects(&extra).unwrap();
        let multi_out = a.save().unwrap();
        let mut s = Asset::open(&single, SEED).unwrap();
        extend_cards(&mut s, 20).unwrap();
        s.preload_new_objects(&[]).unwrap();
        let single_out = s.save().unwrap();
        std::fs::write(dir.join("out-multi.bin"), &multi_out).unwrap();
        std::fs::write(dir.join("out-single.bin"), &single_out).unwrap();
        std::fs::write(dir.join("out-motion.bin"), &motion_out).unwrap();

        let a = Asset::open(&multi_out, 0).unwrap();
        let shot = a.with_field("_packViews").unwrap();
        assert_eq!(a.get(shot).unwrap().array_at("_packViews").unwrap().len(), 32);
        assert_eq!(a.get(a.with_field("_cardViews").unwrap()).unwrap().array_at("_cardViews").unwrap().len(), 20);
        let main = a.get(a.component(a.gameobject("FrontOpeningTimeline").unwrap(), "PlayableDirector").unwrap()).unwrap().local_at("m_PlayableAsset").unwrap();
        a.track(main, "Track15").unwrap();
        a.track(main, "Track32").unwrap();
        let tl = a.named("MonoBehaviour", "PackOpenMultiFrontOpeningTimeline32").unwrap();
        a.track(tl, "PackControlTrack32").unwrap();
        let m = Asset::open(&motion_out, 0).unwrap();
        let clip = m.get(m.named("AnimationClip", "C_PackOpenMulti_32_Column_slide").unwrap()).unwrap();
        let b = clips::sample(clip).unwrap();
        let root = vec3(binding(&b, "", 1).unwrap());
        let last = vec3(binding(&b, "Pack32/PackOffset", 1).unwrap());
        let end = add(root[root.len() - 1], last[last.len() - 1]);
        assert!(end[1].abs() < 3e-3 && (end[2] - 2.3).abs() < 3e-3, "{end:?}");
        // Every inserted pack starts its fall from the same place.
        let leave = |i: usize| {
            let c = vec3(binding(&b, &format!("Pack{i}/PackOffset"), 1).unwrap());
            let k = 35 + 6 * (i - 7);
            add(root[k], c[k])
        };
        let first = leave(8);
        for i in 9..=29 {
            let at = leave(i);
            assert!((at[1] - first[1]).abs() < 3e-3 && (at[2] - first[2]).abs() < 3e-3, "pack {i} leaves at {at:?}, pack 8 at {first:?}");
        }
        let s = Asset::open(&single_out, 0).unwrap();
        assert_eq!(s.get(s.with_field("_cardViews").unwrap()).unwrap().array_at("_cardViews").unwrap().len(), 20);
    }
}
