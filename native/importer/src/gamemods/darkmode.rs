//! Dark mode. The interface gets its colors from three places, all changed
//! here:
//! - the palette asset, read by key by many elements when they appear;
//! - the elements of each interface prefab: panels are white shapes of the
//!   shared sprite atlases tinted by the element color or by a gradient
//!   effect, pictograms are white shapes tinted with the text color, and texts
//!   carry their own color.
//!
//! Neutral colors (white, grays, the dark text color) get their lightness
//! inverted: light surfaces turn dark, dark texts and pictograms turn light.
//! Colored accents, shadows, pictures and white labels are kept.
use super::asset::{expect, Asset};
use super::unity::Value;
use super::Workspace;
use anyhow::{Context, Result};
use serde_json::{json, Value as Json};
use std::collections::{HashMap, HashSet};

const PALETTE: &str = "Common/UI/Configs/Common/ColorPalette/ColorPaletteGroupAsset.asset_bundles";
/// Palettes of the general interface (the others are Pokémon types, battle
/// effects and other colored themes).
const PALETTES: &[&str] = &["CommonColor", "CommonGradientColor"];
/// Background gradients chosen per screen (collection, trophies): only their
/// near-white entries are darkened, colored themes are kept.
const BACKGROUNDS: &str = "BgGradientColor";
const COLORS: &[&str] = &["Color1", "Color2", "Color3", "Color4", "Color5", "Color6", "Color7"];
const GRADIENT: &[&str] = &["color1", "color2", "color3", "color4", "color5", "color6", "color7"];
/// Interface prefabs, and the textures folder whose non-picture bundles are
/// the shared sprite atlases.
const PREFABS: &str = "Common/UI/Prefabs/";
const TEXTURES: &str = "Common/UI/Textures/";
/// Colors whose channels differ less than this are neutral (white, grays,
/// the dark text color).
const NEUTRAL: f64 = 0.22;
const SEED: u64 = 0x4441_524b;

pub fn apply(ws: &mut Workspace, _settings: &Json) -> Result<Json> {
    let mut a = Asset::open(&ws.asset(PALETTE)?, SEED)?;
    let changed = darken_palette(&mut a)?;
    expect(changed > 0, "interface palette colors")?;
    ws.set_asset(PALETTE, a.save()?);

    let shapes = white_shapes(ws)?;
    expect(shapes.values().any(|s| *s == Shape::Panel), "interface panel shapes")?;
    let mut prefabs = 0;
    for name in ws.asset_names(PREFABS) {
        let mut a = Asset::open(&ws.asset(&name)?, SEED).with_context(|| name.clone())?;
        if darken_prefab(&mut a, &shapes).with_context(|| name.clone())? > 0 {
            ws.set_asset(&name, a.save()?);
            prefabs += 1;
        }
    }
    expect(prefabs > 0, "interface prefabs")?;
    Ok(json!({}))
}

/// Darkens the common palettes; returns the number of colors changed.
fn darken_palette(a: &mut Asset) -> Result<usize> {
    let structure = |e: anyhow::Error| anyhow::anyhow!("game structure changed: {e:#}");
    let group = a.with_field("colorPaletteList").map_err(structure)?;
    let mut changed = 0;
    let mut found = 0;
    let v = a.edit(group)?;
    for palette in v.array_at_mut("colorPaletteList")? {
        let key = palette.str_at("PaletteKey").unwrap_or_default().to_owned();
        if key.ends_with(BACKGROUNDS) {
            for element in palette.array_at_mut("ColorPaletteElementList")? {
                changed += darken_background(element)?;
            }
            continue;
        }
        if !PALETTES.contains(&key.as_str()) {
            continue;
        }
        found += 1;
        for element in palette.array_at_mut("ColorPaletteElementList")? {
            for field in COLORS {
                let Ok(c) = color(element, field) else { continue };
                if c[3] < 0.99 {
                    continue;
                }
                if let Some(rgb) = invert([c[0], c[1], c[2]]) {
                    set_color(element, field, rgb)?;
                    changed += 1;
                }
            }
        }
    }
    expect(found == PALETTES.len(), "common interface palettes")?;
    Ok(changed)
}

/// Darkens a background gradient whose visible colors are all near white,
/// transparent ends included (their color still shows in the blend).
fn darken_background(element: &mut Value) -> Result<usize> {
    let colors: Vec<_> = COLORS.iter().filter_map(|f| color(element, f).ok().map(|c| (*f, c))).collect();
    let pale = |c: &[f64; 4]| {
        let rgb = [c[0], c[1], c[2]];
        hsl(rgb).2 >= 0.72 && chroma(rgb) < 0.1
    };
    let visible: Vec<_> = colors.iter().filter(|(_, c)| c[3] > 0.01).collect();
    if visible.is_empty() || !visible.iter().all(|(_, c)| pale(c)) {
        return Ok(0);
    }
    let mut changed = 0;
    for (field, c) in &colors {
        if !pale(c) {
            continue;
        }
        if let Some(rgb) = darken([c[0], c[1], c[2]], Level::Background) {
            set_color(element, field, rgb)?;
            changed += 1;
        }
    }
    Ok(changed)
}

// ---- sprite shapes --------------------------------------------------------------

/// A sprite drawn white, whose color is the element's: a surface (panel,
/// button, frame) or a pictogram.
#[derive(Clone, Copy, PartialEq, Eq, Debug)]
enum Shape {
    Panel,
    Glyph,
}

/// White sprites of the shared atlases, by (file name, path ID).
type Shapes = HashMap<(String, i64), Shape>;

fn white_shapes(ws: &mut Workspace) -> Result<Shapes> {
    let atlases: Vec<_> = ws.asset_names(TEXTURES).into_iter().filter(|n| !n.ends_with(".png_bundles")).collect();
    expect(!atlases.is_empty(), "interface sprite atlases")?;
    let mut shapes = Shapes::new();
    for name in atlases {
        let a = Asset::open(&ws.asset(&name)?, 0).with_context(|| name.clone())?;
        atlas_shapes(&a, &mut shapes).with_context(|| name.clone())?;
    }
    Ok(shapes)
}

fn atlas_shapes(a: &Asset, shapes: &mut Shapes) -> Result<()> {
    let file = a.file_name().to_owned();
    let mut textures = HashMap::new();
    let sprites: Vec<_> = a.ids().filter(|p| a.kind(*p) == "Sprite").collect();
    for pid in sprites {
        let s = a.get(pid)?;
        let Some(rd) = render_data(a, s)? else { continue };
        let tex = rd.at("texture")?.local()?;
        if tex == 0 {
            continue;
        }
        if let std::collections::hash_map::Entry::Vacant(e) = textures.entry(tex) {
            e.insert(a.texture(tex)?);
        }
        let border = ["x", "y", "z", "w"].iter().any(|k| s.at(&format!("m_Border.{k}")).and_then(|v| v.as_f64()).unwrap_or(0.0) > 0.0);
        let rect = ["x", "y", "width", "height"].map(|k| rd.at(&format!("textureRect.{k}")).and_then(|v| v.as_f64()));
        let [Ok(x), Ok(y), Ok(w), Ok(h)] = rect else { continue };
        if let Some(shape) = classify(&textures[&tex], [x, y, w, h], border) {
            shapes.insert((file.clone(), pid), shape);
        }
    }
    Ok(())
}

/// Where a sprite's pixels are: its packed atlas entry, else its own data.
fn render_data<'a>(a: &'a Asset, s: &'a Value) -> Result<Option<&'a Value>> {
    let atlas = s.at("m_SpriteAtlas").and_then(|v| v.local()).unwrap_or(0);
    if atlas == 0 {
        return Ok(s.get("m_RD"));
    }
    let key = s.at("m_RenderDataKey")?;
    for entry in a.get(atlas)?.array_at("m_RenderDataMap")? {
        let (k, v) = entry.pair()?;
        if k == key {
            return Ok(Some(v));
        }
    }
    Ok(None)
}

/// A sprite drawn light and colorless is a shape colored by its element. A
/// 9-sliced one is a surface or frame (white, possibly with soft shading);
/// otherwise every visible pixel must be white, and the shape is a surface
/// when it fills its bounds, else a pictogram.
fn classify(img: &image::RgbaImage, [x, y, w, h]: [f64; 4], border: bool) -> Option<Shape> {
    let (iw, ih) = (img.width() as i64, img.height() as i64);
    // Texture rects count rows from the bottom; the decoded image from the top.
    let x0 = (x.floor() as i64).clamp(0, iw);
    let x1 = ((x + w).ceil() as i64).clamp(0, iw);
    let y0 = ((ih as f64 - (y + h)).floor() as i64).clamp(0, ih);
    let y1 = ((ih as f64 - y).ceil() as i64).clamp(0, ih);
    let (mut weight, mut neutral, mut mean, mut covered, mut soft, mut total) = (0.0, 0.0, [0.0; 3], 0u64, 0u64, 0u64);
    for py in y0..y1 {
        for px in x0..x1 {
            let [r, g, b, alpha] = img.get_pixel(px as u32, py as u32).0;
            let a = alpha as f64 / 255.0;
            weight += a;
            if r.max(g).max(b) - r.min(g).min(b) < 20 {
                neutral += a;
            }
            for (m, c) in mean.iter_mut().zip([r, g, b]) {
                *m += a * c as f64 / 255.0;
            }
            covered += (alpha > 25) as u64;
            soft += (alpha > 25 && alpha < 200) as u64;
            total += 1;
        }
    }
    if weight == 0.0 {
        return None;
    }
    let mean = mean.map(|m| m / weight);
    let max = mean.iter().copied().fold(f64::MIN, f64::max);
    let min = mean.iter().copied().fold(f64::MAX, f64::min);
    let light = (mean[0] + mean[1] + mean[2]) / 3.0;
    if border {
        return (max - min < 0.12 && light >= 0.75).then_some(Shape::Panel);
    }
    if neutral / weight < 0.9 || light < 0.8 {
        return None;
    }
    // Surfaces fill their bounds, or are large filled shapes. Large soft
    // shadows (a third to half of their pixels half-transparent) shade
    // surfaces too; pictograms have crisp strokes, and sparkle effects are
    // almost entirely soft.
    let solid = covered as f64 >= 0.75 * total as f64 || (w.max(h) > 160.0 && solidity(img, [x0, y0, x1, y1]) > 0.97);
    let soft = soft as f64 / covered.max(1) as f64;
    let glow = w.min(h) > 80.0 && (0.3..0.5).contains(&soft);
    Some(if solid || glow { Shape::Panel } else { Shape::Glyph })
}

/// Share of the pixels between the first and last visible pixel of each row
/// that are visible: 1 for a filled shape (a pill, a bubble), lower for
/// outlined pictograms.
fn solidity(img: &image::RgbaImage, [x0, y0, x1, y1]: [i64; 4]) -> f64 {
    let (mut inside, mut visible) = (0u64, 0u64);
    for py in y0..y1 {
        let row: Vec<bool> = (x0..x1).map(|px| img.get_pixel(px as u32, py as u32).0[3] > 25).collect();
        if let (Some(a), Some(b)) = (row.iter().position(|v| *v), row.iter().rposition(|v| *v)) {
            inside += (b - a + 1) as u64;
            visible += row[a..=b].iter().filter(|v| **v).count() as u64;
        }
    }
    if inside == 0 { 0.0 } else { visible as f64 / inside as f64 }
}

// ---- prefabs ------------------------------------------------------------------------

/// What an interface element draws.
#[derive(Clone, Copy, PartialEq, Eq)]
enum Role {
    Surface,
    Glyph,
    Text,
    /// A pure white image without sprite: a sprite set while playing, or a
    /// plain rectangle colored by a gradient effect.
    Blank,
}

/// Darkens the surfaces of one prefab and lightens its dark texts and
/// pictograms; returns the number of colors changed.
fn darken_prefab(a: &mut Asset, shapes: &Shapes) -> Result<usize> {
    let own = a.file_name().to_owned();
    let externals: Vec<String> = a.externals().iter().map(|p| p.rsplit('/').next().unwrap_or(p).to_owned()).collect();
    let mut roles = Vec::new();
    let mut gradients = Vec::new();
    for pid in a.ids() {
        if a.kind(pid) != "MonoBehaviour" {
            continue;
        }
        let v = a.get(pid)?;
        if v.has("color1") && v.has("gradientStyle") {
            gradients.push(pid);
        } else if let Some(role) = role(v, &own, &externals, shapes)? {
            roles.push((pid, role));
        }
    }
    let objects = |want: Role| -> HashSet<i64> {
        roles.iter().filter(|(_, r)| *r == want).filter_map(|(p, _)| a.gameobject_of(*p).ok()).collect()
    };
    let surfaces = objects(Role::Surface);
    let blanks = objects(Role::Blank);
    let gradient_objects: HashSet<i64> = gradients.iter().filter_map(|p| a.gameobject_of(*p).ok()).collect();

    let mut changed = 0;
    // A gradient effect multiplies the element color: on a surface, the
    // gradient carries the dark color and the element keeps its own.
    // A blank rectangle under an opaque light gradient is a background.
    for pid in gradients {
        let go = a.gameobject_of(pid)?;
        let v = a.get(pid)?;
        let opaque = GRADIENT[..2].iter().all(|f| {
            color(v, f).is_ok_and(|c| c[3] > 0.99 && darken([c[0], c[1], c[2]], Level::Raised).is_some())
        });
        if !surfaces.contains(&go) && !(blanks.contains(&go) && opaque) {
            continue;
        }
        let v = a.edit(pid)?;
        for field in GRADIENT {
            let Ok(c) = color(v, field) else { continue };
            if let Some(rgb) = darken([c[0], c[1], c[2]], Level::Raised) {
                set_color(v, field, rgb)?;
                changed += 1;
            }
        }
    }
    for (pid, role) in roles {
        let go = a.gameobject_of(pid)?;
        let v = a.get(pid)?;
        match role {
            Role::Surface if !gradient_objects.contains(&go) => {
                let c = color(v, "m_Color")?;
                if let Some(rgb) = darken([c[0], c[1], c[2]], Level::Raised) {
                    set_color(a.edit(pid)?, "m_Color", rgb)?;
                    changed += 1;
                }
            }
            Role::Glyph => {
                let c = color(v, "m_Color")?;
                if let Some(rgb) = lighten([c[0], c[1], c[2]]) {
                    set_color(a.edit(pid)?, "m_Color", rgb)?;
                    changed += 1;
                }
            }
            Role::Text => {
                let field = if v.has("m_fontColor") { "m_fontColor" } else { "m_Color" };
                let c = color(v, field)?;
                if let Some(rgb) = lighten([c[0], c[1], c[2]]) {
                    let v = a.edit(pid)?;
                    set_color(v, field, rgb)?;
                    if v.has("m_fontColor32") {
                        let [r, g, b] = rgb.map(|x| (x * 255.0).round().clamp(0.0, 255.0) as u32);
                        let alpha = (c[3] * 255.0).round().clamp(0.0, 255.0) as u32;
                        v.set("m_fontColor32.rgba", Value::U32(r | g << 8 | b << 16 | alpha << 24))?;
                    }
                    if field != "m_Color" && color(v, "m_Color").is_ok_and(|m| m == c) {
                        set_color(v, "m_Color", rgb)?;
                    }
                    changed += 1;
                }
            }
            Role::Surface | Role::Blank => {}
        }
    }
    Ok(changed)
}

/// The role of a UI graphic: texts and images of a white shape; None for
/// pictures, images whose sprite is set while playing, and other graphics
/// (touch areas, 3D views).
fn role(v: &Value, own: &str, externals: &[String], shapes: &Shapes) -> Result<Option<Role>> {
    if !v.has("m_Color") || !v.has("m_RaycastTarget") {
        return Ok(None);
    }
    if v.has("m_fontColor") || v.has("m_FontData") {
        return Ok(Some(Role::Text));
    }
    let Some(sprite) = v.get("m_Sprite") else { return Ok(None) };
    let (file, path) = sprite.pptr()?;
    if path == 0 {
        // Without sprite: a plain rectangle when its color is a light gray.
        let c = color(v, "m_Color")?;
        if c[..3].iter().all(|x| *x > 0.995) {
            return Ok(Some(Role::Blank));
        }
        return Ok(darken([c[0], c[1], c[2]], Level::Raised).is_some().then_some(Role::Surface));
    }
    let file = match file {
        0 => own,
        f => match externals.get(f as usize - 1) {
            Some(name) => name.as_str(),
            None => return Ok(None),
        },
    };
    let sliced = matches!(v.get("m_Type").map(|t| t.as_i64()), Some(Ok(1 | 2)));
    Ok(match shapes.get(&(file.to_owned(), path)) {
        Some(Shape::Panel) => Some(Role::Surface),
        Some(Shape::Glyph) if sliced => Some(Role::Surface),
        Some(Shape::Glyph) => Some(Role::Glyph),
        None => None,
    })
}

// ---- colors -------------------------------------------------------------------------

fn color(v: &Value, field: &str) -> Result<[f64; 4]> {
    let c = |k: &str| v.at(&format!("{field}.{k}")).and_then(|x| x.as_f64());
    Ok([c("r")?, c("g")?, c("b")?, c("a")?])
}

fn set_color(v: &mut Value, field: &str, rgb: [f64; 3]) -> Result<()> {
    for (k, x) in ["r", "g", "b"].into_iter().zip(rgb) {
        v.set(&format!("{field}.{k}"), Value::F32(x as f32)).context("color")?;
    }
    Ok(())
}

/// Hue of the dark surfaces (the slate blue of the game's dark backgrounds).
const SLATE: f64 = 210.0 / 360.0;

fn chroma(rgb: [f64; 3]) -> f64 {
    let max = rgb.iter().copied().fold(f64::MIN, f64::max);
    let min = rgb.iter().copied().fold(f64::MAX, f64::min);
    max - min
}

fn neutral(rgb: [f64; 3]) -> bool {
    chroma(rgb) < NEUTRAL
}

/// Where a dark surface sits: the palette colors make the screen
/// backgrounds, the panels and buttons drawn by each screen sit above them.
/// (The light theme separates both with soft highlights and shadows, which
/// do not show on dark colors.)
#[derive(Clone, Copy)]
enum Level {
    Background,
    Raised,
}

/// The dark counterpart of a light neutral color (surfaces). Lightness
/// keeps its order, the near-white range (backgrounds about 0.94, panels
/// 0.98–1) being spread; grays used as frames or disabled states end
/// slightly lighter. Surfaces take a slate hue, except bluish and violet
/// tints, kept faintly.
fn darken(rgb: [f64; 3], level: Level) -> Option<[f64; 3]> {
    let (h, s, l) = hsl(rgb);
    if l < 0.5 || !neutral(rgb) {
        return None;
    }
    let t = ((l - 0.85) / 0.15).clamp(0.0, 1.0);
    let l = match level {
        Level::Background if l >= 0.85 => 0.07 + 0.13 * t.powi(3),
        Level::Background => 0.07 + (0.85 - l) * 0.7,
        Level::Raised if l >= 0.85 => 0.165 + 0.085 * t * t,
        Level::Raised => 0.165 + (0.85 - l) * 0.5,
    };
    let cool = (0.5..0.8).contains(&h) && s > 0.05;
    let h = if cool { h } else { SLATE };
    Some(rgb_of(h, (s * 0.5).clamp(0.16, 0.3), l))
}

/// The light counterpart of a dark neutral color (texts, pictograms).
fn lighten(rgb: [f64; 3]) -> Option<[f64; 3]> {
    let (h, s, l) = hsl(rgb);
    if l >= 0.5 || !neutral(rgb) {
        return None;
    }
    Some(rgb_of(h, s * 0.6, 1.0 - l * 0.45))
}

/// Palette colors serve surfaces and texts alike: light ones (backgrounds,
/// frames) darken, dark ones (texts) lighten, and the middle grays of
/// secondary texts and icons read well on both and are kept.
fn invert(rgb: [f64; 3]) -> Option<[f64; 3]> {
    let (_, _, l) = hsl(rgb);
    if l >= 0.72 {
        darken(rgb, Level::Background)
    } else if l < 0.45 {
        lighten(rgb)
    } else {
        None
    }
}

fn hsl([r, g, b]: [f64; 3]) -> (f64, f64, f64) {
    let max = r.max(g).max(b);
    let min = r.min(g).min(b);
    let l = (max + min) / 2.0;
    let d = max - min;
    if d < 1e-9 {
        return (0.0, 0.0, l);
    }
    let s = if l > 0.5 { d / (2.0 - max - min) } else { d / (max + min) };
    let h = if max == r {
        (g - b) / d + if g < b { 6.0 } else { 0.0 }
    } else if max == g {
        (b - r) / d + 2.0
    } else {
        (r - g) / d + 4.0
    } / 6.0;
    (h, s, l)
}

fn rgb_of(h: f64, s: f64, l: f64) -> [f64; 3] {
    if s < 1e-9 {
        return [l; 3];
    }
    let q = if l < 0.5 { l * (1.0 + s) } else { l + s - l * s };
    let p = 2.0 * l - q;
    let channel = |t: f64| {
        let t = t.rem_euclid(1.0);
        if t < 1.0 / 6.0 {
            p + (q - p) * 6.0 * t
        } else if t < 0.5 {
            q
        } else if t < 2.0 / 3.0 {
            p + (q - p) * (2.0 / 3.0 - t) * 6.0
        } else {
            p
        }
    };
    [channel(h + 1.0 / 3.0), channel(h), channel(h - 1.0 / 3.0)]
}

#[cfg(test)]
mod tests {
    use super::*;

    fn rgb(hex: u32) -> [f64; 3] {
        [hex >> 16, hex >> 8 & 0xff, hex & 0xff].map(|c| c as f64 / 255.0)
    }
    fn bytes(c: [f64; 3]) -> [u8; 3] {
        c.map(|x| (x * 255.0).round() as u8)
    }

    #[test]
    fn neutral_colors_turn_dark() {
        // White surface → dark, dark text → light, accents kept, and each
        // direction only applies to its kind of element.
        assert!(bytes(invert(rgb(0xfcfdfc)).unwrap()).iter().all(|c| *c < 70));
        // White panels stay above the grayer backgrounds, both slate.
        let panel = darken(rgb(0xf1f7fa), Level::Raised).unwrap();
        let background = darken(rgb(0xf0f7fa), Level::Background).unwrap();
        assert!(hsl(panel).2 > hsl(background).2 + 0.06);
        assert!(panel[2] > panel[0] && background[2] > background[0]);
        // Warm pastels do not turn brown.
        let cream = darken(rgb(0xfdfbef), Level::Raised).unwrap();
        assert!(cream[2] > cream[0], "{:?}", bytes(cream));
        assert!(bytes(invert(rgb(0x3a4452)).unwrap()).iter().all(|c| *c > 170));
        assert!(invert(rgb(0xf23e44)).is_none());
        assert!(darken(rgb(0xf0f7fa), Level::Raised).is_some() && darken(rgb(0x3a4452), Level::Raised).is_none());
        assert!(lighten(rgb(0x3a4452)).is_some() && lighten(rgb(0xffffff)).is_none());
    }

    #[test]
    fn white_shapes_are_classified() {
        let mut img = image::RgbaImage::new(40, 20);
        // Left: a filled white square; right: a thin white cross on transparent.
        for y in 0..20 {
            for x in 0..20 {
                img.put_pixel(x, y, image::Rgba([250, 251, 252, 255]));
            }
            img.put_pixel(30, y, image::Rgba([255, 255, 255, 255]));
        }
        for x in 20..40 {
            img.put_pixel(x, 10, image::Rgba([255, 255, 255, 255]));
        }
        assert_eq!(classify(&img, [0.0, 0.0, 20.0, 20.0], false), Some(Shape::Panel));
        assert_eq!(classify(&img, [20.0, 0.0, 20.0, 20.0], false), Some(Shape::Glyph));
        assert_eq!(classify(&img, [20.0, 0.0, 20.0, 20.0], true), Some(Shape::Panel));
        for y in 0..20 {
            for x in 0..20 {
                img.put_pixel(x, y, image::Rgba([240, 60, 60, 255]));
            }
        }
        assert_eq!(classify(&img, [0.0, 0.0, 20.0, 20.0], true), None);
    }

    fn game_file(name: &str) -> Option<Vec<u8>> {
        let dir = std::env::var("PTCGP_TEST_GAMEFILES").ok()?;
        std::fs::read(std::path::Path::new(&dir).join(name)).ok()
    }

    #[test]
    fn palette_from_game_files() {
        let Some(bundle) = game_file("palette.bundle") else { return };
        let mut a = Asset::open(&bundle, SEED).unwrap();
        assert!(darken_palette(&mut a).unwrap() > 20);
        let out = a.save().unwrap();
        let a = Asset::open(&out, 0).unwrap();
        let v = a.get(a.with_field("colorPaletteList").unwrap()).unwrap();
        let color = |palette: &str, key: &str| {
            let p = v.array_at("colorPaletteList").unwrap().iter().find(|p| p.str_at("PaletteKey").ok() == Some(palette)).unwrap();
            let e = p.array_at("ColorPaletteElementList").unwrap().iter().find(|e| e.str_at("ElementKey").ok() == Some(key)).unwrap();
            ["r", "g", "b"].map(|c| e.at(&format!("Color1.{c}")).unwrap().as_f64().unwrap())
        };
        assert!(color("CommonColor", "WHITE_100").iter().all(|c| *c < 0.3));
        assert!(color("CommonColor", "BLACK").iter().all(|c| *c > 0.66));
        assert!((color("CommonColor", "RED_100")[0] - 0xf2 as f64 / 255.0).abs() < 1e-3);
        assert!((color("PokemonTypeColor", "NORMAL_100")[0] - 0xde as f64 / 255.0).abs() < 1e-3);
        // The collection background darkens, its colored themes stay.
        assert!(color("AlbumBgGradientColor", "DEFAULT").iter().all(|c| *c < 0.2));
        assert!((color("AlbumBgGradientColor", "FIRE")[0] - 1.0).abs() < 1e-3);
        assert!(color("ProfireTrophyBgGradientColor", "Gray").iter().all(|c| *c < 0.2));
        assert!((color("ProfireTrophyBgGradientColor", "Gold")[0] - 0xf4 as f64 / 255.0).abs() < 1e-3);
    }

    #[test]
    fn home_from_game_files() {
        // atlas.bundle = Common/UI/Textures/Common_bundles,
        // home.bundle = Common/UI/Prefabs/Home/HomeUITopWindow.prefab_bundles.
        let (Some(atlas), Some(home)) = (game_file("atlas.bundle"), game_file("home.bundle")) else { return };
        let mut shapes = Shapes::new();
        let atlas = Asset::open(&atlas, 0).unwrap();
        atlas_shapes(&atlas, &mut shapes).unwrap();
        let shape = |name: &str| shapes.get(&(atlas.file_name().to_owned(), atlas.named("Sprite", name).unwrap())).copied();
        assert_eq!(shape("cmn_base_round_r32"), Some(Shape::Panel));
        assert_eq!(shape("cmn_img_neumorphism_inner_shadow_round_r44"), Some(Shape::Panel));
        assert_eq!(shape("cmn_pict_time"), Some(Shape::Glyph));
        assert_eq!(shape("cmn_icn_stamina_pve"), None);

        let mut a = Asset::open(&home, SEED).unwrap();
        let changed = darken_prefab(&mut a, &shapes).unwrap();
        assert!(changed > 20, "{changed}");
        let a = Asset::open(&a.save().unwrap(), 0).unwrap();
        // The pack button base: a white panel shape with a light gradient.
        let lightness = |pid: i64, field: &str| {
            let c = color(a.get(pid).unwrap(), field).unwrap();
            hsl([c[0], c[1], c[2]]).2
        };
        let gradients: Vec<_> = a.ids().filter(|p| a.get(*p).unwrap().has("gradientStyle")).collect();
        assert!(gradients.iter().any(|p| lightness(*p, "color1") < 0.2));
        let texts: Vec<_> = a.ids().filter(|p| a.get(*p).unwrap().has("m_fontColor")).collect();
        assert!(texts.iter().all(|p| {
            let c = color(a.get(*p).unwrap(), "m_fontColor").unwrap();
            invert([c[0], c[1], c[2]]).is_none() || hsl([c[0], c[1], c[2]]).2 >= 0.5
        }));
    }
}
