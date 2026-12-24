//! A number between two round buttons, which can also be typed. The page gets
//! it once the typing stops, at the nearest value allowed.

use crate::i18n::t;
use crate::ui::forms;
use crate::ui::game_icons;
use crate::ui::game_look::{round_button, Look};
use crate::ui::kit::pal;
use crate::ui::tasks::after;
use gpui_kit::component::input::{Input, InputEvent, InputState};
use gpui_kit::prelude::FluentBuilder as _;
use gpui_kit::*;
use std::time::Duration;

/// The numbers a field takes.
#[derive(Clone, Debug, PartialEq)]
pub enum Steps {
    /// Any number between two; the buttons go to the next multiple of `step`.
    Range { min: i64, max: i64, step: i64 },
    /// Only these, in any order.
    List(Vec<i64>),
}

impl Steps {
    /// The nearest number allowed; in a list, the one just below.
    fn nearest(&self, value: i64) -> i64 {
        match self {
            Steps::Range { min, max, .. } => value.clamp(*min, *max),
            Steps::List(list) => list.iter().copied().filter(|v| *v <= value).max().or(list.iter().copied().min()).unwrap_or(value),
        }
    }

    /// The numbers the buttons give.
    fn around(&self, value: i64) -> [Option<i64>; 2] {
        match self {
            Steps::Range { min, max, step } => [
                (value > *min).then(|| ((value - 1).div_euclid(*step) * step).max(*min)),
                (value < *max).then(|| ((value.div_euclid(*step) + 1) * step).min(*max)),
            ],
            Steps::List(list) => [list.iter().copied().filter(|v| *v < value).max(), list.iter().copied().filter(|v| *v > value).min()],
        }
    }
}

/// The user chose this number.
pub struct NumberChanged(pub i64);

pub struct NumberField {
    /// Of the two buttons.
    ids: [&'static str; 2],
    input: Entity<InputState>,
    value: i64,
    steps: Steps,
    /// The text has to follow the value, on render.
    pending: bool,
    _typing: Task<()>,
    _sub: Subscription,
}

impl EventEmitter<NumberChanged> for NumberField {}

impl NumberField {
    pub fn new(ids: [&'static str; 2], steps: Steps, window: &mut Window, cx: &mut Context<Self>) -> Self {
        let input = forms::text_state("", "", window, cx);
        let sub = cx.subscribe(&input, |this: &mut Self, _, event: &InputEvent, cx| match event {
            InputEvent::Change => { this._typing = after(cx, Duration::from_millis(700), |this: &mut Self, cx| this.typed(false, cx)); cx.notify() }
            InputEvent::PressEnter { .. } | InputEvent::Blur => { this._typing = Task::ready(()); this.typed(true, cx) }
            InputEvent::Focus => {}
        });
        NumberField { ids, input, value: steps.nearest(0), steps, pending: true, _typing: Task::ready(()), _sub: sub }
    }

    /// Shows the page's number, without an event.
    pub fn show(&mut self, value: i64, steps: Steps, cx: &mut Context<Self>) {
        if (value, &steps) == (self.value, &self.steps) { return }
        (self.value, self.steps, self.pending) = (value, steps, true);
        cx.notify();
    }

    /// Takes the text; an empty one gets its number back once it is left.
    fn typed(&mut self, left: bool, cx: &mut Context<Self>) {
        let text = forms::text(&self.input, cx);
        if text.trim().is_empty() && !left { return }
        let value = text.trim().parse().map_or(self.value, |value| self.steps.nearest(value));
        self.pending = text != value.to_string();
        if value != self.value { self.choose(value, cx) }
        cx.notify();
    }

    fn choose(&mut self, value: i64, cx: &mut Context<Self>) {
        self.value = value;
        cx.emit(NumberChanged(value));
        cx.notify();
    }
}

impl Render for NumberField {
    fn render(&mut self, window: &mut Window, cx: &mut Context<Self>) -> impl IntoElement {
        let look = Look::new(&pal(cx), game_icons::font(cx));
        if std::mem::take(&mut self.pending) { forms::set_text(&self.input, &self.value.to_string(), window, cx) }
        let around = self.steps.around(self.value);
        let button = |i: usize, glyph: &str, label: &str, cx: &mut Context<Self>| round_button(self.ids[i], glyph, t(label), 28., around[i].is_some(), &look)
            .when_some(around[i], |d, value| d.on_click(cx.listener(move |this, _, _, cx| { cx.stop_propagation(); this.pending = true; this.choose(value, cx) })));
        // The field grows with the number.
        let digits = forms::text(&self.input, cx).chars().count().max(2) as f32;
        div().flex().flex_none().items_center().gap(px(10.))
            .child(button(0, "minus", "common.less", cx))
            .child(div().id("number").flex_none().w(px(12. + 11.5 * digits)).on_click(|_, _, cx| cx.stop_propagation())
                .child(Input::new(&self.input).appearance(false).p_0().h(px(28.)).text_center().font_family(look.font).text_size(px(18.)).font_weight(FontWeight::BOLD)))
            .child(button(1, "plus", "common.more", cx))
    }
}

#[cfg(test)]
mod tests {
    use super::Steps;

    #[test]
    fn numbers_stay_allowed() {
        let (list, range) = (Steps::List(vec![1, 5, 10, 50]), Steps::Range { min: 3, max: 120, step: 5 });
        assert_eq!([0, 7, 50, 999].map(|v| list.nearest(v)), [1, 5, 50, 50]);
        assert_eq!([-3, 3, 100, 999].map(|v| range.nearest(v)), [3, 3, 100, 120]);
        assert_eq!([list.around(10), list.around(50)], [[Some(5), Some(50)], [Some(10), None]]);
    }

    #[test]
    fn buttons_go_to_round_numbers() {
        let range = Steps::Range { min: 3, max: 118, step: 5 };
        assert_eq!([3, 5, 17, 118].map(|v| range.around(v)), [[None, Some(5)], [Some(3), Some(10)], [Some(15), Some(20)], [Some(115), None]]);
        let single = Steps::Range { min: 1, max: 200, step: 1 };
        assert_eq!([1, 100, 200].map(|v| single.around(v)), [[None, Some(2)], [Some(99), Some(101)], [Some(199), None]]);
    }
}
