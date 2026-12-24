//! Shows one element of a page: the page scrolls smoothly to it, then the
//! element lights up while a wave underlines its title.

use crate::ui::game_look::color;
use gpui_kit::*;
use std::cell::Cell;
use std::rc::Rc;
use std::time::Instant;

/// Seconds of the scrolling, when there is something to scroll.
const TRAVEL: f32 = 0.5;
/// Seconds of the light: a pause, then it rises, stays and goes.
const PAUSE: f32 = 0.2;
const RISE: f32 = 0.35;
const STAY: f32 = 1.4;
const FADE: f32 = 0.7;
/// Seconds the wave takes to run under the title, from the end of the pause.
const WAVE: f32 = 0.5;
/// Frames to wait for an element that is not on the page.
const PATIENCE: u32 = 120;

struct Travel { started: Instant, from: Pixels, to: Pixels }

impl Travel {
    fn duration(&self) -> f32 { if (self.to - self.from).abs() > px(1.) { TRAVEL } else { 0. } }
}

#[derive(Default)]
pub struct Spotlight {
    /// The scrolling of the page, which has to follow it.
    pub scroll: ScrollHandle,
    target: Option<&'static str>,
    place: Rc<Cell<Option<Bounds<Pixels>>>>,
    waited: u32,
    travel: Option<Travel>,
}

/// How bright the element is and how far the wave went, `t` seconds after the
/// scrolling; none once it is over.
fn light(t: f32) -> Option<(f32, f32)> {
    let t = t - PAUSE;
    let smooth = |x: f32| { let x = x.clamp(0., 1.); x * x * (3. - 2. * x) };
    (t < RISE + STAY + FADE).then(|| (smooth(t / RISE).min(1. - smooth((t - RISE - STAY) / FADE)), 1. - (1. - (t / WAVE).clamp(0., 1.)).powi(2)))
}

/// Where the page has to scroll so that the element is in its middle, as far
/// as the page goes. Offsets are negative, as the scroll handle counts them.
fn centered(offset: f32, view: (f32, f32), place: (f32, f32), max: f32) -> f32 {
    let (middle, target) = (view.0 + view.1 / 2., place.0 + place.1 / 2.);
    (offset + middle - target).clamp(-max.max(0.), 0.)
}

impl Spotlight {
    /// Starts at the next render of the page.
    pub fn show(&mut self, target: &'static str) {
        self.target = Some(target);
        (self.waited, self.travel) = (0, None);
        self.place.set(None);
    }

    /// Moves everything one frame further; to call when the page renders.
    pub fn advance(&mut self, window: &mut Window) {
        if self.target.is_none() { return }
        match &self.travel {
            None => {
                // The element is placed by the first render that has it.
                self.waited += 1;
                if let Some(place) = self.place.get() {
                    let (from, view) = (self.scroll.offset().y, self.scroll.bounds());
                    let pair = |b: Bounds<Pixels>| (f32::from(b.origin.y), f32::from(b.size.height));
                    let to = centered(from.into(), pair(view), pair(place), self.scroll.max_offset().y.into());
                    self.travel = Some(Travel { started: Instant::now(), from, to: px(to) });
                } else if self.waited > PATIENCE {
                    self.target = None;
                    return;
                }
            }
            Some(travel) => {
                let t = travel.started.elapsed().as_secs_f32();
                let duration = travel.duration();
                // Once there, the page is the user's to scroll.
                if duration > 0. && t < duration + 0.05 {
                    let eased = ease_in_out((t / duration).min(1.));
                    self.scroll.set_offset(point(self.scroll.offset().x, travel.from + (travel.to - travel.from) * eased));
                }
                if light(t - duration).is_none() {
                    (self.target, self.travel) = (None, None);
                    return;
                }
            }
        }
        window.request_animation_frame();
    }

    fn now(&self, id: &str) -> Option<(f32, f32)> {
        if self.target != Some(id) { return None }
        self.travel.as_ref().map_or(Some((0., 0.)), |travel| light(travel.started.elapsed().as_secs_f32() - travel.duration()))
    }

    /// The light of an element, to put first in it. The element is `relative`.
    pub fn glow(&self, id: &str, radius: f32) -> Option<Div> {
        let (glow, _) = self.now(id)?;
        let place = self.place.clone();
        Some(div().absolute().inset_0().rounded(px(radius)).bg(color(0xF5B301, 0.24 * glow)).border_1().border_color(color(0xF5B301, 0.6 * glow))
            .child(canvas(move |bounds, _, _| place.set(Some(bounds)), |_, _, _, _| {}).absolute().inset_0()))
    }

    /// The wave under a title, to put in it. The title is `relative` and no
    /// wider than its text.
    pub fn wave(&self, id: &str) -> Option<Div> {
        let (glow, run) = self.now(id)?;
        Some(div().absolute().left_0().right_0().top(relative(1.)).mt(px(-2.)).h(px(6.)).child(canvas(|_, _, _| {}, move |bounds, _, window, _| {
            let length = f32::from(bounds.size.width) * run;
            if length < 1. { return }
            let at = |x: f32| point(bounds.origin.x + px(x), bounds.origin.y + px(2.5 + 1.5 * (x * std::f32::consts::TAU / 9.).sin()));
            let mut path = PathBuilder::stroke(px(1.6));
            path.move_to(at(0.));
            for step in 1..=length as usize { path.line_to(at(step as f32)) }
            if let Ok(path) = path.build() { window.paint_path(path, color(0xF29D0A, glow)) }
        }).size_full()))
    }
}

#[cfg(test)]
mod tests {
    use super::{centered, light, FADE, PAUSE, RISE, STAY, WAVE};

    #[test]
    fn the_light_rises_stays_and_goes() {
        assert_eq!(light(0.), Some((0., 0.)));
        assert_eq!(light(PAUSE + WAVE + 0.1), Some((1., 1.)));
        let (glow, wave) = light(PAUSE + RISE + STAY + FADE * 0.9).unwrap();
        assert!(glow < 0.1 && wave == 1.);
        assert_eq!(light(PAUSE + RISE + STAY + FADE + 0.01), None);
    }

    #[test]
    fn the_page_stops_at_its_ends() {
        // In the middle of a long page, at its top and at its bottom.
        assert_eq!(centered(0., (100., 400.), (900., 100.), 2000.), -650.);
        assert_eq!(centered(0., (100., 400.), (120., 50.), 2000.), 0.);
        assert_eq!(centered(-50., (100., 400.), (900., 100.), 300.), -300.);
        assert_eq!(centered(0., (100., 400.), (400., 50.), 0.), 0.);
    }
}
