//! The colors of the dark theme, as native/importer/src/gamemods/darkmode.rs
//! computes them for the interface files (`darken`, `is_shadow`), so that
//! the screens recolored here match the rest of the interface.

use alloc::vec::Vec;

/// UnityEngine.Color (four floats, passed in registers).
#[repr(C)]
#[derive(Clone, Copy, PartialEq, Debug)]
pub struct Color {
    pub r: f32,
    pub g: f32,
    pub b: f32,
    pub a: f32,
}

type Rgb = [f32; 3];

/// Mean color of the light picture of the start-up screen
/// (title_splash_base, #ecf3f8).
const SPLASH: Rgb = [236.0 / 255.0, 243.0 / 255.0, 248.0 / 255.0];
/// Colors whose channels differ less than this are neutral.
const NEUTRAL: f32 = 0.22;
const SLATE: f32 = 210.0 / 360.0;
const SHADOW: Rgb = [0.0, 0.01, 0.03];

#[derive(Clone, Copy)]
enum Level {
    Background,
    Raised,
}

fn rgb(c: Color) -> Rgb {
    [c.r, c.g, c.b]
}

fn with(rgb: Rgb, a: f32) -> Color {
    Color { r: rgb[0], g: rgb[1], b: rgb[2], a }
}

/// The tint that turns the light picture of the start-up screen into the
/// dark background, for a graphic drawn white (or pale) over it.
pub fn splash_tint(c: Color) -> Option<Color> {
    if c.a <= 0.01 || !pale(rgb(c)) {
        return None;
    }
    let dark = darken(SPLASH, Level::Background)?;
    Some(with([c.r * dark[0] / SPLASH[0], c.g * dark[1] / SPLASH[1], c.b * dark[2] / SPLASH[2]], c.a))
}

/// A graphic of the transition window: light panels become raised dark
/// surfaces and navy shadows turn black. White graphics are the pictograms
/// drawn over the panels (loading icon): they keep their contrast as they
/// are.
pub fn surface(c: Color) -> Option<Color> {
    if c.a <= 0.01 {
        return None;
    }
    if is_shadow(c) {
        return Some(with(SHADOW, c.a));
    }
    if c.r >= 0.995 && c.g >= 0.995 && c.b >= 0.995 {
        return None;
    }
    darken(rgb(c), Level::Raised).map(|dark| with(dark, c.a))
}

/// A plain light color covering the whole screen becomes the dark
/// background; pure white (flashes) is kept.
pub fn backdrop(c: Color) -> Option<Color> {
    if c.a <= 0.01 || (c.r >= 0.995 && c.g >= 0.995 && c.b >= 0.995) || !pale(rgb(c)) {
        return None;
    }
    darken(rgb(c), Level::Background).map(|dark| with(dark, c.a))
}

/// A gradient drawn behind a whole screen: when every visible color is near
/// white, it becomes the dark background, transparent ends included.
pub fn background_gradient(colors: &[Color]) -> Option<Vec<Color>> {
    let near_white = |c: &Color| hsl(rgb(*c)).2 >= 0.72 && chroma(rgb(*c)) < 0.1;
    let mut visible = colors.iter().filter(|c| c.a > 0.01).peekable();
    visible.peek()?;
    if !visible.all(near_white) {
        return None;
    }
    Some(
        colors
            .iter()
            .map(|c| match near_white(c).then(|| darken(rgb(*c), Level::Background)).flatten() {
                Some(dark) => with(dark, c.a),
                None => *c,
            })
            .collect(),
    )
}

fn pale(c: Rgb) -> bool {
    hsl(c).2 >= 0.85 && chroma(c) < NEUTRAL
}

fn chroma(c: Rgb) -> f32 {
    c[0].max(c[1]).max(c[2]) - c[0].min(c[1]).min(c[2])
}

fn is_shadow(c: Color) -> bool {
    let (h, s, l) = hsl(rgb(c));
    c.a < 0.8 && l < 0.4 && s > 0.5 && (0.5..0.75).contains(&h)
}

/// The dark counterpart of a light neutral color (darkmode.rs `darken`).
fn darken(c: Rgb, level: Level) -> Option<Rgb> {
    let (h, s, l) = hsl(c);
    if l < 0.5 || chroma(c) >= NEUTRAL {
        return None;
    }
    let t = ((l - 0.85) / 0.15).clamp(0.0, 1.0);
    let l = match level {
        Level::Background if l >= 0.85 => 0.07 + 0.13 * t * t * t,
        Level::Background => 0.07 + (0.85 - l) * 0.7,
        Level::Raised if l >= 0.85 => 0.165 + 0.085 * t * t,
        Level::Raised => 0.165 + (0.85 - l) * 0.5,
    };
    let cool = (0.5..0.8).contains(&h) && s > 0.05;
    let h = if cool { h } else { SLATE };
    Some(rgb_of(h, (s * 0.5).clamp(0.16, 0.3), l))
}

fn hsl([r, g, b]: Rgb) -> (f32, f32, f32) {
    let max = r.max(g).max(b);
    let min = r.min(g).min(b);
    let l = (max + min) / 2.0;
    let d = max - min;
    if d < 1e-6 {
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

fn rgb_of(h: f32, s: f32, l: f32) -> Rgb {
    if s < 1e-6 {
        return [l; 3];
    }
    let q = if l < 0.5 { l * (1.0 + s) } else { l + s - l * s };
    let p = 2.0 * l - q;
    let channel = |t: f32| {
        let t = t - (t as i32) as f32 + if t < 0.0 { 1.0 } else { 0.0 };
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

    fn hex(c: Color) -> [u8; 3] {
        [(c.r * 255.0 + 0.5) as u8, (c.g * 255.0 + 0.5) as u8, (c.b * 255.0 + 0.5) as u8]
    }

    #[test]
    fn matches_the_interface_files() {
        // Values of darkmode.rs for the same inputs.
        let wipe = background_gradient(&[with([0.945, 0.969, 0.98], 1.0), with([0.906, 0.937, 0.965], 1.0)]).unwrap();
        assert_eq!(hex(wipe[0]), [0x18, 0x23, 0x27]);
        assert_eq!(hex(wipe[1]), [0x13, 0x18, 0x1d]);
        assert_eq!(hex(surface(with([0.941, 0.969, 0.98], 1.0)).unwrap()), [0x29, 0x3c, 0x43]);
        let tint = splash_tint(with([1.0; 3], 1.0)).unwrap();
        assert_eq!(hex(with([SPLASH[0] * tint.r, SPLASH[1] * tint.g, SPLASH[2] * tint.b], 1.0)), [0x15, 0x1c, 0x22]);
    }

    #[test]
    fn darkens_light_backdrops_but_not_flashes() {
        assert_eq!(hex(backdrop(with([0.914, 0.945, 0.973], 1.0)).unwrap()), [0x13, 0x1a, 0x21]);
        assert!(backdrop(with([0.833, 0.894, 0.934], 1.0)).is_some());
        assert_eq!(backdrop(with([1.0; 3], 1.0)), None);
        assert_eq!(backdrop(with([0.092, 0.135, 0.153], 1.0)), None);
    }

    #[test]
    fn keeps_pictograms_and_blackens_shadows() {
        assert_eq!(surface(with([1.0; 3], 1.0)), None);
        assert_eq!(surface(with([0.0, 0.216, 0.514], 0.4)), Some(with(SHADOW, 0.4)));
        assert_eq!(background_gradient(&[with([0.2, 0.5, 0.9], 1.0), with([1.0; 3], 1.0)]), None);
    }
}
