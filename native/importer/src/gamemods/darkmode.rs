//! Dark mode. The interface gets its colors from three places, all changed
//! here:
//! - the palette asset, read while playing by the palette bindings of many
//!   elements (and by code), by palette key and color number;
//! - the elements of each interface prefab: panels are white shapes of the
//!   shared sprite atlases tinted by the element color or by a gradient
//!   effect, pictograms are white shapes tinted with the text color, and texts
//!   carry their own color.
//!
//! Neutral colors (white, grays, the dark text color) change by use: light
//! surfaces turn dark, texts and pictograms keep their contrast with the
//! background (dark ones turn light, white ones stay), and the tints of
//! pictures and of icons set while playing are kept. Navy shadows turn black,
//! light gradients darken as a whole, and colored accents are kept.
//!
//! A palette color serves several uses: it gets the color of its most
//! common one, and the graphics of the other uses are bound to a copy of the
//! palette made for their use (an unknown palette key stops the game).
//!
//! Outside the interface, the pale textures of the default battle field are
//! darkened as pictures, and the publishers' logos of the splash screen are
//! lightened in their atlas. The transition window, the start-up screen and
//! the light backdrops under the collection belong to scenes these files do
//! not reach: the dark mode's game module (native/android/mods/darkmode)
//! recolors them in memory with the colors computed here.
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
    let shapes = white_shapes(ws)?;
    expect(shapes.values().any(|s| *s == Shape::Panel), "interface panel shapes")?;
    let mut prefabs = Vec::new();
    let mut uses = Uses::new();
    for name in ws.asset_names(PREFABS) {
        let a = Asset::open(&ws.asset(&name)?, SEED).with_context(|| name.clone())?;
        let g = graphics(&a, &shapes).with_context(|| name.clone())?;
        count_uses(&a, &g, &mut uses)?;
        prefabs.push((name, a, g));
    }

    let mut a = Asset::open(&ws.asset(PALETTE)?, SEED)?;
    let (changed, bound) = darken_palette(&mut a, &uses)?;
    expect(changed > 0, "interface palette colors")?;
    ws.set_asset(PALETTE, a.save()?);

    let mut changed = 0;
    for (name, mut a, g) in prefabs {
        if darken_prefab(&mut a, &g, &bound).with_context(|| name.clone())? > 0 {
            ws.set_asset(&name, a.save()?);
            changed += 1;
        }
    }
    expect(changed > 0, "interface prefabs")?;

    darken_battle_field(ws)?;
    lighten_logos(ws)?;
    Ok(json!({}))
}

/// Textures of the default battle field (the play mat of each side, the
/// center plate, its rim, the energy zones and the sky behind): pale
/// pictures, darkened as pictures (see [`darken_picture`]). Cosmetic play
/// mats are kept.
const BATTLE_FIELD: &str = "Common/Asset3d/Supply/PlayMat/Common/Models/Textures/";
const BATTLE_TEXTURES: &[&str] = &[
    "Battle_PlayMat_Player",
    "Battle_PlayMat_Oppo",
    "Battle_CenterPlate",
    "Battle_OuterCircle",
    "Battle_Energyzone",
    "Battle_Back_sphere",
];

fn darken_battle_field(ws: &mut Workspace) -> Result<()> {
    for name in BATTLE_TEXTURES {
        let name = format!("{BATTLE_FIELD}{name}.png_bundles");
        let mut a = Asset::open(&ws.asset(&name)?, SEED).with_context(|| name.clone())?;
        let textures: Vec<_> = a.ids().filter(|p| a.kind(*p) == "Texture2D").collect();
        expect(textures.len() == 1, "battle field texture")?;
        let mut img = a.texture(textures[0]).with_context(|| name.clone())?;
        for p in img.pixels_mut() {
            let rgb = darken_picture([p[0], p[1], p[2]].map(|c| c as f64 / 255.0));
            for (k, c) in rgb.into_iter().enumerate() {
                p[k] = (c * 255.0).round().clamp(0.0, 255.0) as u8;
            }
        }
        a.set_texture(textures[0], &img)?;
        ws.set_asset(&name, a.save()?);
    }
    Ok(())
}

/// The dark counterpart of a pale picture: light neutral and pastel areas
/// turn into dark slate (or their own cool hue) keeping their order, so
/// light lines stay lighter than their ground; colored areas keep their hue
/// and saturation, darker. Both blend on the colorfulness, so edges between
/// them stay smooth.
fn darken_picture(rgb: [f64; 3]) -> [f64; 3] {
    let (h, s, l) = hsl(rgb);
    let c = chroma(rgb);
    let t = ((l - 0.55) / 0.45).clamp(0.0, 1.0);
    let cool = (0.45..0.97).contains(&h) && s > 0.05;
    let pale = rgb_of(if cool { h } else { SLATE }, (s * 0.5).clamp(0.18, 0.4), 0.09 + 0.17 * t.powf(1.6));
    let colored = rgb_of(h, (s * 0.9).min(1.0), (l * 0.5).clamp(0.08, 0.4));
    let w = ((c - 0.18) / 0.24).clamp(0.0, 1.0);
    let w = w * w * (3.0 - 2.0 * w);
    [0, 1, 2].map(|k| pale[k] * (1.0 - w) + colored[k] * w)
}

/// The publishers' logos of the splash screen, dark on the light splash:
/// on the dark one they turn light (black ones near white, colored ones
/// lighter, keeping their hue). They sit in pages of the interface atlas.
const LOGO_ATLAS: &str = "Common/UI/Textures/_Others_bundles";
const LOGOS: &[&str] = &["title_logo_tpc", "title_logo_creatures", "title_logo_dena"];

fn lighten_logos(ws: &mut Workspace) -> Result<()> {
    let mut a = Asset::open(&ws.asset(LOGO_ATLAS)?, SEED)?;
    let mut pages: HashMap<i64, Vec<[u32; 4]>> = HashMap::new();
    for pid in a.ids().filter(|p| a.kind(*p) == "Sprite").collect::<Vec<_>>() {
        let s = a.get(pid)?;
        if !LOGOS.contains(&s.str_at("m_Name").unwrap_or_default()) {
            continue;
        }
        let Some(rd) = render_data(&a, s)? else { continue };
        let tex = rd.at("texture")?.local()?;
        let [x, y, w, h] = ["x", "y", "width", "height"].map(|k| rd.at(&format!("textureRect.{k}")).and_then(|v| v.as_f64()));
        let rect = [x?, y?, w?, h?].map(|v| v.round().max(0.0) as u32);
        pages.entry(tex).or_default().push(rect);
    }
    expect(pages.values().map(Vec::len).sum::<usize>() == LOGOS.len(), "splash logos")?;
    for (tex, rects) in pages {
        let mut img = a.texture(tex)?;
        let height = img.height();
        for [x, y, w, h] in rects {
            // Sprite rectangles count rows from the bottom.
            let top = height.saturating_sub(y + h);
            for py in top..(top + h).min(height) {
                for px in x..(x + w).min(img.width()) {
                    let p = img.get_pixel_mut(px, py);
                    let rgb = [p[0], p[1], p[2]].map(|c| c as f64 / 255.0);
                    let light = ink(rgb).unwrap_or_else(|| {
                        let (h, s, l) = hsl(rgb);
                        if neutral(rgb) { rgb } else { rgb_of(h, s, l.max(0.7)) }
                    });
                    for (k, c) in light.into_iter().enumerate() {
                        p[k] = (c * 255.0).round().clamp(0.0, 255.0) as u8;
                    }
                }
            }
        }
        a.set_texture(tex, &img)?;
    }
    ws.set_asset(LOGO_ATLAS, a.save()?);
    Ok(())
}

/// How a graphic uses its color.
#[derive(Clone, Copy, PartialEq, Eq, Hash, Debug)]
enum Use {
    Surface,
    /// Texts and pictograms.
    Ink,
    /// A tint of a picture, kept.
    Picture,
}

/// How the graphics bound to each common palette color use it.
type Uses = HashMap<String, HashMap<Use, usize>>;

/// The common palette colors as the game set them, by element key, and the
/// use they now serve.
type Bound = HashMap<String, ([f64; 4], Use)>;

/// The color of a use: a palette color serves surfaces, texts, pictograms
/// and pictures alike, and only gets the color of its most common use; the
/// graphics of the other uses leave the palette (see [`darken_prefab`]).
fn mapped(c: [f64; 4], to: Use) -> [f64; 3] {
    let rgb = [c[0], c[1], c[2]];
    if is_shadow(c) {
        return SHADOW;
    }
    match to {
        Use::Surface if c[3] > 0.99 => darken(rgb, Level::Background).unwrap_or(rgb),
        Use::Ink if c[3] > 0.3 => ink(rgb).unwrap_or(rgb),
        _ => rgb,
    }
}

/// The most common use of a palette color; one no interface graphic binds
/// (set by code) is a surface when light, an ink when dark.
fn dominant(uses: Option<&HashMap<Use, usize>>, c: [f64; 4]) -> Use {
    if let Some((u, _)) = uses.and_then(|u| u.iter().max_by_key(|(u, n)| (**n, **u == Use::Ink))) {
        return *u;
    }
    match hsl([c[0], c[1], c[2]]).2 {
        l if l >= 0.72 => Use::Surface,
        l if l < 0.5 => Use::Ink,
        _ => Use::Picture,
    }
}

/// Darkens the common palettes; returns the number of colors changed and the
/// common colors with their use.
fn darken_palette(a: &mut Asset, uses: &Uses) -> Result<(usize, Bound)> {
    let structure = |e: anyhow::Error| anyhow::anyhow!("game structure changed: {e:#}");
    let group = a.with_field("colorPaletteList").map_err(structure)?;
    let mut changed = 0;
    let mut found = 0;
    let mut bound = Bound::new();
    let mut copies = Vec::new();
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
        if key == PALETTES[0] {
            // One copy per use, same elements and numbers: animations of
            // the graphics that leave the common palette change the color
            // number, still read from their copy.
            let mut copy = palette.clone();
            copy.set("PaletteKey", Value::str(&use_palette(Use::Picture)))?;
            copies.push(copy.clone());
            for to in [Use::Surface, Use::Ink] {
                let mut copy = copy.clone();
                copy.set("PaletteKey", Value::str(&use_palette(to)))?;
                for element in copy.array_at_mut("ColorPaletteElementList")? {
                    let Ok(c) = color(element, COLORS[0]) else { continue };
                    set_color(element, COLORS[0], mapped(c, to))?;
                }
                copies.push(copy);
            }
        }
        for element in palette.array_at_mut("ColorPaletteElementList")? {
            if key == PALETTES[1] {
                changed += darken_gradient(element, GRADIENT_PALETTE)?;
                continue;
            }
            let Ok(c) = color(element, COLORS[0]) else { continue };
            let name = element.str_at("ElementKey").unwrap_or_default().to_owned();
            let to = dominant(uses.get(&name), c);
            let rgb = mapped(c, to);
            if rgb != [c[0], c[1], c[2]] {
                set_color(element, COLORS[0], rgb)?;
                changed += 1;
            }
            bound.insert(name, (c, to));
        }
    }
    expect(found == PALETTES.len(), "common interface palettes")?;
    v.array_at_mut("colorPaletteList")?.extend(copies);
    Ok((changed, bound))
}

/// The copy of the common palette for a use.
fn use_palette(to: Use) -> String {
    format!("{}DarkMode{to:?}", PALETTES[0])
}

/// Which colors of a gradient decide whether it is a light surface: the
/// gradient palette's first two (the others are unused defaults), the
/// prefab gradients' used ones (see [`used_colors`]).
const GRADIENT_PALETTE: usize = 2;

/// The colors a gradient effect draws: two, and one more per middle point
/// of its offset option; the others keep unused defaults (often black).
fn used_colors(v: &Value) -> usize {
    let mids = v.at("offsetOption").and_then(|o| o.as_i64()).unwrap_or(0).clamp(0, 5) as usize;
    2 + mids
}

/// Darkens a light gradient as a whole (all its light colors, faint tints
/// included), or leaves it: a colored gradient is an accent.
fn darken_gradient(v: &mut Value, decisive: usize) -> Result<usize> {
    let fields: &[&str] = if v.has(COLORS[0]) { COLORS } else { GRADIENT };
    let colors: Vec<_> = fields.iter().filter_map(|f| color(v, f).ok().map(|c| (*f, c))).collect();
    let light = |c: &[f64; 4]| darken_tinted([c[0], c[1], c[2]], Level::Raised).is_some();
    let visible: Vec<_> = colors.iter().take(decisive).filter(|(_, c)| c[3] > 0.01).collect();
    if visible.is_empty() || !visible.iter().all(|(_, c)| light(c)) {
        return Ok(0);
    }
    let mut changed = 0;
    for (field, c) in &colors {
        if let Some(rgb) = darken_tinted([c[0], c[1], c[2]], Level::Raised) {
            set_color(v, field, rgb)?;
            changed += 1;
        }
    }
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
    /// A picture, or an icon whose sprite is set while playing: its color
    /// is a tint, kept.
    Picture,
}

/// Names of the images without sprite that get an icon while playing.
const ICONS: &[&str] = &["icn", "icon", "expansion"];

/// The graphics of a prefab.
struct Graphics {
    roles: Vec<(i64, Role)>,
    gradients: Vec<i64>,
    /// Palette bindings: the component that sets a graphic's color from the
    /// palette while playing.
    setters: Vec<i64>,
}

fn graphics(a: &Asset, shapes: &Shapes) -> Result<Graphics> {
    let own = a.file_name().to_owned();
    let externals: Vec<String> = a.externals().iter().map(|p| p.rsplit('/').next().unwrap_or(p).to_owned()).collect();
    let mut g = Graphics { roles: Vec::new(), gradients: Vec::new(), setters: Vec::new() };
    for pid in a.ids() {
        if a.kind(pid) != "MonoBehaviour" {
            continue;
        }
        let v = a.get(pid)?;
        if v.has("color1") && v.has("gradientStyle") {
            g.gradients.push(pid);
        } else if v.has("paletteKey") && v.has("paletteElementKey") && v.has("paletteElementNo") {
            g.setters.push(pid);
        } else {
            let name = a.gameobject_of(pid).ok().and_then(|go| a.name(go)).unwrap_or_default();
            if let Some(role) = role(v, name, &own, &externals, shapes)? {
                g.roles.push((pid, role));
            }
        }
    }
    Ok(g)
}

impl Role {
    fn usage(self) -> Use {
        match self {
            Role::Surface | Role::Blank => Use::Surface,
            Role::Glyph | Role::Text => Use::Ink,
            Role::Picture => Use::Picture,
        }
    }
}

/// The common palette colors a prefab binds, with the use of each graphic.
fn bindings<'a>(a: &'a Asset, g: &'a Graphics) -> impl Iterator<Item = (i64, String, Use)> + 'a {
    let by_object: HashMap<i64, Role> = g.roles.iter().filter_map(|(p, r)| Some((a.gameobject_of(*p).ok()?, *r))).collect();
    g.setters.iter().filter_map(move |pid| {
        let v = a.get(*pid).ok()?;
        if v.str_at("paletteKey").ok()? != PALETTES[0] {
            return None;
        }
        let role = by_object.get(&a.gameobject_of(*pid).ok()?)?;
        Some((*pid, v.str_at("paletteElementKey").ok()?.to_owned(), role.usage()))
    })
}

fn count_uses(a: &Asset, g: &Graphics, uses: &mut Uses) -> Result<()> {
    for (_, key, usage) in bindings(a, g) {
        *uses.entry(key).or_default().entry(usage).or_default() += 1;
    }
    Ok(())
}

/// Darkens the surfaces of one prefab and lightens its dark texts and
/// pictograms; returns the number of colors changed. A graphic bound to a
/// common palette color that now serves another use moves to the copy of
/// the palette for its own use.
fn darken_prefab(a: &mut Asset, g: &Graphics, bound: &Bound) -> Result<usize> {
    let objects = |want: Role| -> HashSet<i64> {
        g.roles.iter().filter(|(_, r)| *r == want).filter_map(|(p, _)| a.gameobject_of(*p).ok()).collect()
    };
    let surfaces = objects(Role::Surface);
    let blanks = objects(Role::Blank);
    let gradient_objects: HashSet<i64> = g.gradients.iter().filter_map(|p| a.gameobject_of(*p).ok()).collect();

    let mut changed = 0;
    let leaving: Vec<(i64, Use)> = bindings(a, g)
        .filter(|(_, key, usage)| bound.get(key).is_some_and(|(c, to)| mapped(*c, *usage) != mapped(*c, *to)))
        .map(|(pid, _, usage)| (pid, usage))
        .collect();
    for (pid, usage) in leaving {
        a.edit(pid)?.set("paletteKey", Value::str(&use_palette(usage)))?;
        changed += 1;
    }
    // A gradient effect multiplies the element color: on a surface, the
    // gradient carries the dark color and the element keeps its own.
    // A blank rectangle under a light gradient is a background, or the fade
    // of a scrolled list into it.
    for &pid in &g.gradients {
        let go = a.gameobject_of(pid)?;
        let v = a.get(pid)?;
        let used = used_colors(v);
        let colors: Vec<_> = GRADIENT[..used].iter().filter_map(|f| color(v, f).ok()).collect();
        let light = colors.iter().any(|c| c[3] > 0.99)
            && colors.iter().all(|c| darken_tinted([c[0], c[1], c[2]], Level::Raised).is_some());
        if !surfaces.contains(&go) && !(blanks.contains(&go) && light) {
            continue;
        }
        changed += darken_gradient(a.edit(pid)?, used)?;
    }
    for &(pid, role) in &g.roles {
        let go = a.gameobject_of(pid)?;
        let v = a.get(pid)?;
        match role {
            Role::Surface | Role::Glyph if is_shadow(color(v, "m_Color")?) => {
                set_color(a.edit(pid)?, "m_Color", SHADOW)?;
                changed += 1;
            }
            Role::Surface if !gradient_objects.contains(&go) => {
                let c = color(v, "m_Color")?;
                if let Some(rgb) = darken([c[0], c[1], c[2]], Level::Raised) {
                    set_color(a.edit(pid)?, "m_Color", rgb)?;
                    changed += 1;
                }
            }
            Role::Glyph => {
                let c = color(v, "m_Color")?;
                if let Some(rgb) = ink([c[0], c[1], c[2]]) {
                    set_color(a.edit(pid)?, "m_Color", rgb)?;
                    changed += 1;
                }
            }
            Role::Text => {
                let field = if v.has("m_fontColor") { "m_fontColor" } else { "m_Color" };
                let c = color(v, field)?;
                if let Some(rgb) = ink([c[0], c[1], c[2]]) {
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
            Role::Surface | Role::Blank | Role::Picture => {}
        }
    }
    Ok(changed)
}

/// The role of a UI graphic: texts, images of a white shape and pictures;
/// None for other graphics (touch areas, 3D views).
fn role(v: &Value, name: &str, own: &str, externals: &[String], shapes: &Shapes) -> Result<Option<Role>> {
    if !v.has("m_Color") || !v.has("m_RaycastTarget") {
        return Ok(None);
    }
    if v.has("m_fontColor") || v.has("m_FontData") {
        return Ok(Some(Role::Text));
    }
    let Some(sprite) = v.get("m_Sprite") else { return Ok(None) };
    let (file, path) = sprite.pptr()?;
    if path == 0 {
        // Without sprite: an icon set while playing, or a plain rectangle
        // when its color is a light gray.
        if ICONS.iter().any(|i| name.contains(i)) && !name.contains("base") {
            return Ok(Some(Role::Picture));
        }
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
            None => return Ok(Some(Role::Picture)),
        },
    };
    let sliced = matches!(v.get("m_Type").map(|t| t.as_i64()), Some(Ok(1 | 2)));
    Ok(Some(match shapes.get(&(file.to_owned(), path)) {
        Some(Shape::Panel) => Role::Surface,
        Some(Shape::Glyph) if sliced => Role::Surface,
        Some(Shape::Glyph) => Role::Glyph,
        None => Role::Picture,
    }))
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

/// The dark counterpart of a light color of a gradient: neutral ones as
/// [`darken`], faint cool and pink tints (pastels) keeping their hue.
fn darken_tinted(rgb: [f64; 3], level: Level) -> Option<[f64; 3]> {
    if neutral(rgb) {
        return darken(rgb, level);
    }
    let (h, s, l) = hsl(rgb);
    if l < 0.72 || chroma(rgb) >= PASTEL {
        return None;
    }
    let dark = darken([l; 3], level)?;
    // Dark yellows and oranges look brown: those take the slate hue.
    let h = if (0.45..0.97).contains(&h) { h } else { SLATE };
    Some(rgb_of(h, (s * 0.4).clamp(0.2, 0.4), hsl(dark).2))
}

/// Colors whose channels differ less than this are faint tints.
const PASTEL: f64 = 0.35;

/// The ink of the dark theme (texts, pictograms): contrast with the
/// background is kept rather than lightness, so dark texts turn light and
/// secondary grays stay secondary; near-white texts (on colored or dark
/// surfaces) are kept.
fn ink(rgb: [f64; 3]) -> Option<[f64; 3]> {
    let (h, s, l) = hsl(rgb);
    if l >= 0.9 || !neutral(rgb) {
        return None;
    }
    let target = (0.14 + (1.0 - l) * 1.25).min(0.92);
    if (target - l).abs() < 0.03 {
        return None;
    }
    Some(rgb_of(h, s * 0.6, target))
}

/// The shadows of the light theme are navy and translucent: a blue glow on
/// dark surfaces. They turn black.
fn is_shadow(c: [f64; 4]) -> bool {
    let (h, s, l) = hsl([c[0], c[1], c[2]]);
    c[3] < 0.8 && l < 0.4 && s > 0.5 && (0.5..0.75).contains(&h)
}
const SHADOW: [f64; 3] = [0.0, 0.01, 0.03];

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
    fn pale_pictures_turn_dark() {
        // The battle mat: lavender ground, white lines, blue and red halves.
        let ground = darken_picture(rgb(0xdcdcf5));
        let line = darken_picture(rgb(0xf4f6fd));
        let (blue, red) = (darken_picture(rgb(0x6fa6e6)), darken_picture(rgb(0xec8a7c)));
        assert!(hsl(ground).2 < 0.25 && hsl(line).2 < 0.3);
        assert!(hsl(line).2 > hsl(ground).2 + 0.03);
        assert!(blue[2] > blue[0] + 0.15 && red[0] > red[2] + 0.15);
        assert!(hsl(blue).2 < 0.4 && hsl(red).2 < 0.4);
    }

    #[test]
    fn neutral_colors_turn_dark() {
        // White surface → dark, dark text → light, accents kept, and each
        // direction only applies to its kind of element.
        assert!(bytes(darken(rgb(0xfcfdfc), Level::Background).unwrap()).iter().all(|c| *c < 70));
        // White panels stay above the grayer backgrounds, both slate.
        let panel = darken(rgb(0xf1f7fa), Level::Raised).unwrap();
        let background = darken(rgb(0xf0f7fa), Level::Background).unwrap();
        assert!(hsl(panel).2 > hsl(background).2 + 0.06);
        assert!(panel[2] > panel[0] && background[2] > background[0]);
        // Warm pastels do not turn brown.
        let cream = darken(rgb(0xfdfbef), Level::Raised).unwrap();
        assert!(cream[2] > cream[0], "{:?}", bytes(cream));
        assert!(bytes(ink(rgb(0x3a4452)).unwrap()).iter().all(|c| *c > 200));
        assert!(ink(rgb(0xf23e44)).is_none() && darken(rgb(0xf23e44), Level::Raised).is_none());
        assert!(darken(rgb(0xf0f7fa), Level::Raised).is_some() && darken(rgb(0x3a4452), Level::Raised).is_none());
        // White texts stay white; secondary grays stay below primary texts.
        assert!(ink(rgb(0xfcfdfc)).is_none());
        let (primary, secondary) = (ink(rgb(0x3a4452)).unwrap(), ink(rgb(0x707e93)).unwrap());
        assert!(hsl(secondary).2 > 0.65 && hsl(secondary).2 < hsl(primary).2 - 0.1);
        // Navy shadows turn black; pastel gradient colors keep their hue.
        assert!(is_shadow([0.0, 0.216, 0.514, 0.4]) && !is_shadow([0.0, 0.216, 0.514, 1.0]));
        let pink = darken_tinted(rgb(0xffb4e5), Level::Raised).unwrap();
        assert!(hsl(pink).2 < 0.3 && pink[0] > pink[1]);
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
        // Without bindings (colors set by code): light ones are surfaces,
        // dark ones inks.
        let (changed, bound) = darken_palette(&mut a, &Uses::new()).unwrap();
        assert!(changed > 20);
        assert_eq!(bound["WHITE_100"].1, Use::Surface);
        assert_eq!(bound["BLACK"].1, Use::Ink);
        // A color mostly bound by pictures keeps its own.
        let mut uses = Uses::new();
        uses.entry("GRAY_100".into()).or_default().insert(Use::Picture, 9);
        uses.entry("GRAY_100".into()).or_default().insert(Use::Surface, 2);
        let mut b = Asset::open(&bundle, SEED).unwrap();
        assert_eq!(darken_palette(&mut b, &uses).unwrap().1["GRAY_100"].1, Use::Picture);
        let out = a.save().unwrap();
        let a = Asset::open(&out, 0).unwrap();
        let v = a.get(a.with_field("colorPaletteList").unwrap()).unwrap();
        let color = |palette: &str, key: &str| {
            let p = v.array_at("colorPaletteList").unwrap().iter().find(|p| p.str_at("PaletteKey").ok() == Some(palette)).unwrap();
            let e = p.array_at("ColorPaletteElementList").unwrap().iter().find(|e| e.str_at("ElementKey").ok() == Some(key)).unwrap();
            ["r", "g", "b"].map(|c| e.at(&format!("Color1.{c}")).unwrap().as_f64().unwrap())
        };
        assert!(color("CommonColor", "WHITE_100").iter().all(|c| *c < 0.3));
        assert!(color("CommonColor", "BLACK").iter().all(|c| *c > 0.8));
        assert!(color("CommonColor", "SHADOW").iter().all(|c| *c < 0.05));
        // Each use has its copy of the common palette.
        assert!(color("CommonColorDarkModeInk", "BLACK").iter().all(|c| *c > 0.8));
        assert!(color("CommonColorDarkModeInk", "WHITE_100").iter().all(|c| *c > 0.95));
        assert!(color("CommonColorDarkModeSurface", "WHITE_100").iter().all(|c| *c < 0.3));
        assert!(color("CommonColorDarkModeSurface", "BLACK").iter().all(|c| *c < 0.35));
        assert!((color("CommonColorDarkModePicture", "GRAY_100")[0] - 0xe5 as f64 / 255.0).abs() < 1e-3);
        // A light gradient darkens as a whole.
        let half = |key: &str| ["Color1", "Color2"].map(|f| {
            let p = v.array_at("colorPaletteList").unwrap().iter().find(|p| p.str_at("PaletteKey").ok() == Some("CommonGradientColor")).unwrap();
            let e = p.array_at("ColorPaletteElementList").unwrap().iter().find(|e| e.str_at("ElementKey").ok() == Some(key)).unwrap();
            hsl(["r", "g", "b"].map(|c| e.at(&format!("{f}.{c}")).unwrap().as_f64().unwrap())).2
        });
        assert!(half("MAGENTA_200").iter().all(|l| *l < 0.35), "{:?}", half("MAGENTA_200"));
        assert!(half("GRAY_100").iter().all(|l| *l < 0.5));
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
        let g = graphics(&a, &shapes).unwrap();
        let mut uses = Uses::new();
        count_uses(&a, &g, &mut uses).unwrap();
        assert!(uses.contains_key("GRAY_600"), "{uses:?}");
        // GRAY_600 labels on a palette where GRAY_600 serves surfaces leave it.
        let bound: Bound = [("GRAY_600".to_owned(), ([0.44, 0.494, 0.576, 1.0], Use::Surface))].into();
        let changed = darken_prefab(&mut a, &g, &bound).unwrap();
        assert!(changed > 20, "{changed}");
        let a = Asset::open(&a.save().unwrap(), 0).unwrap();
        // The pack button base: a white panel shape with a light gradient.
        let lightness = |pid: i64, field: &str| {
            let c = color(a.get(pid).unwrap(), field).unwrap();
            hsl([c[0], c[1], c[2]]).2
        };
        let left = a.ids().filter(|p| a.get(*p).unwrap().str_at("paletteKey").ok() == Some("CommonColorDarkModeInk")).count();
        assert!(left >= 2, "{left}");
        let gradients: Vec<_> = a.ids().filter(|p| a.get(*p).unwrap().has("gradientStyle")).collect();
        assert!(gradients.iter().any(|p| lightness(*p, "color1") < 0.2));
        let texts: Vec<_> = a.ids().filter(|p| a.get(*p).unwrap().has("m_fontColor")).collect();
        assert!(texts.iter().all(|p| {
            let c = color(a.get(*p).unwrap(), "m_fontColor").unwrap();
            !neutral([c[0], c[1], c[2]]) || hsl([c[0], c[1], c[2]]).2 >= 0.5
        }));
    }
}
