//! A player's view of a battle (`HiddenGame`) turned into a full `Game` the
//! battle AI can play from, at the protobuf wire level.
//!
//! Every field keeps its value under the full message's numbering, found by
//! name. What the player cannot see is guessed: cards of the opponent's hand,
//! deck and face-down cards come first from the cards the game says that
//! player owns but shows nowhere, then from the rest of a known deck list,
//! then from copies of that player's visible cards. Hidden random states and
//! effect bookkeeping get neutral values. Nothing reads the real hidden
//! cards: they are not in the player's view.
//!
//! The view keeps no memory: the opponent's hand is only a count. What a
//! player who follows the battle knows is kept apart (`Knowledge`, learnt
//! from one state of the view to the next): a card seen going into the hand
//! is guessed there, a card seen going back into the deck is not.

use alloc::collections::{BTreeMap, BTreeSet};
use alloc::string::String;
use alloc::vec;
use alloc::vec::Vec;

use crate::pb::{self, all, bytes, encode, get, int, msg, num, parse, sub, text, Field};
use crate::schema::Schema;

type Result<T> = core::result::Result<T, String>;

/// Pokémon cards' master ids start with "PK_" (Trainers with "TR_").
fn is_pokemon(master: &str) -> bool {
    master.starts_with("PK_")
}

struct Card {
    id: u64,
    controller: u64,
    master: String,
}

/// Picks indexes for guessed cards. `fixed` always picks the first, for
/// reproducible tests.
pub struct Picker {
    state: u64,
    fixed: bool,
}

impl Picker {
    pub fn new(seed: u64) -> Picker {
        Picker { state: seed | 1, fixed: false }
    }

    /// For tests: reproducible conversions.
    #[allow(dead_code)]
    pub fn fixed() -> Picker {
        Picker { state: 1, fixed: true }
    }

    fn pick(&mut self, len: usize) -> usize {
        if self.fixed || len == 0 {
            return 0;
        }
        self.state ^= self.state << 13;
        self.state ^= self.state >> 7;
        self.state ^= self.state << 17;
        (self.state % len as u64) as usize
    }
}

/// What following the battle told the viewer about the cards it cannot
/// see, by owner and master card id.
#[derive(Clone, Default)]
pub struct Knowledge {
    /// Cards seen going into the hand, not seen since.
    in_hand: BTreeMap<u64, Vec<String>>,
    /// Cards seen going back into the deck, not seen since.
    in_deck: BTreeMap<u64, Vec<String>>,
    /// Cards seen leaving view together, of which `.2` went to the hand and
    /// the others to the deck (a card picked among revealed ones).
    groups: Vec<(u64, Vec<String>, usize)>,
}

/// One state of the player's view, for `Knowledge::learn`: by player, the
/// hand and deck counts, the master ids of the cards in view and of the
/// hand cards shown by an effect.
pub struct Snapshot {
    players: BTreeMap<u64, Zones>,
}

struct Zones {
    hand: u64,
    library: u64,
    visible: Vec<String>,
    hand_shown: Vec<String>,
}

/// The state of the player's view `hidden`.
pub fn snapshot(s: &Schema, hidden: &[u8]) -> Result<Snapshot> {
    let hg = parse(hidden)?;
    let store_buf = get(&hg, s.number("HiddenGame", "store")?).ok_or("no store")?.data.clone();
    let mut reader = HiddenToGame::new(s, Picker::new(1));
    let mut visible = Vec::new();
    reader.collect(&store_buf, "HiddenStore", &mut visible)?;
    reader.collect_revealed(&store_buf, "HiddenStore")?;
    let store = parse(&store_buf)?;
    let players = sub(&store, s.number("HiddenStore", "players")?);
    let mut out = BTreeMap::new();
    for name in ["player1", "player2"] {
        let Some(pf) = get(&players, s.number("HiddenPlayers", name)?) else { continue };
        let pl = parse(&pf.data)?;
        let pid = num(&sub(&pl, s.number("HiddenPlayer", "id")?), 1);
        let hand = num(&sub(&pl, s.number("HiddenPlayer", "hand")?), s.number("HiddenHand", "count")?);
        let library = num(&sub(&pl, s.number("HiddenPlayer", "library")?), s.number("HiddenLibrary", "count")?);
        let mut seen: Vec<String> = visible.iter().filter(|c| c.controller == pid).map(|c| c.master.clone()).collect();
        seen.sort();
        let mut hand_shown = Vec::new();
        for (_, data) in reader.revealed.get(&pid).cloned().unwrap_or_default() {
            hand_shown.push(reader.read_card(&parse(&data)?)?.master);
        }
        hand_shown.sort();
        out.insert(pid, Zones { hand, library, visible: seen, hand_shown });
    }
    Ok(Snapshot { players: out })
}

/// The cards of `a` not in `b`, as multisets.
fn minus(a: &[String], b: &[String]) -> Vec<String> {
    let mut rest = b.to_vec();
    let mut out = Vec::new();
    for x in a {
        match rest.iter().position(|y| y == x) {
            Some(i) => {
                rest.swap_remove(i);
            }
            None => out.push(x.clone()),
        }
    }
    out
}

fn take(list: Option<&mut Vec<String>>, master: &str) -> bool {
    match list.and_then(|l| l.iter().position(|m| m == master).map(|i| (l, i))) {
        Some((l, i)) => {
            l.swap_remove(i);
            true
        }
        None => false,
    }
}

impl Knowledge {
    /// What changed from `a` to `b` for the players other than `viewer`,
    /// as a player watching the battle sees it; one note per thing learnt.
    pub fn learn(&mut self, a: &Snapshot, b: &Snapshot, viewer: u64) -> Vec<String> {
        let mut notes = Vec::new();
        for (pid, zb) in &b.players {
            if *pid == viewer {
                continue;
            }
            let Some(za) = a.players.get(pid) else { continue };
            let dh = zb.hand as i64 - za.hand as i64;
            let dl = zb.library as i64 - za.library as i64;
            // Cards in view again are no longer hidden.
            for m in minus(&zb.visible, &za.visible) {
                if take(self.in_hand.get_mut(pid), &m) || take(self.in_deck.get_mut(pid), &m) {
                    continue;
                }
                if let Some(g) = self.groups.iter_mut().find(|g| g.0 == *pid && g.1.contains(&m)) {
                    take(Some(&mut g.1), &m);
                    // From the hand when the hand shrank.
                    if dh < 0 && g.2 > 0 {
                        g.2 -= 1;
                    }
                    g.2 = g.2.min(g.1.len());
                }
            }
            self.groups.retain(|g| !g.1.is_empty());
            // Hidden cards went from the hand into the deck (the hand shrinks
            // while the deck grows, whatever the effect): which ones is not
            // shown, so what was known of the hand no longer holds. A hand
            // only briefly smaller (a card being played) leaves the deck as
            // it was and changes nothing.
            let known = self.in_hand.get(pid).map_or(0, |v| v.len()) + self.groups.iter().filter(|g| g.0 == *pid).count();
            if known > 0 && dh < 0 && dl > 0 {
                self.in_hand.remove(pid);
                self.groups.retain(|g| g.0 != *pid);
                notes.push(alloc::format!("player {}: hand cards went into the deck (hand {} -> {}, deck {} -> {}): what was known of the hand is forgotten", pid, za.hand, zb.hand, za.library, zb.library));
            }
            // Cards that left view.
            let gone = minus(&za.visible, &zb.visible);
            if gone.is_empty() {
                continue;
            }
            let (mut shown, mut rest) = (Vec::new(), Vec::new());
            let mut was_shown = za.hand_shown.clone();
            for m in gone {
                if take(Some(&mut was_shown), &m) {
                    shown.push(m);
                } else {
                    rest.push(m);
                }
            }
            if !shown.is_empty() {
                // Hand cards an effect showed: still in the hand unless the
                // hand went back into the deck.
                if dh < 0 && dl > 0 {
                    notes.push(alloc::format!("player {}: shown hand cards may have gone into the deck, not kept: {}", pid, shown.join(", ")));
                } else {
                    notes.push(alloc::format!("player {}: shown hand cards stay in the hand: {}", pid, shown.join(", ")));
                    self.in_hand.entry(*pid).or_default().extend(shown);
                }
            }
            if rest.is_empty() {
                continue;
            }
            let to_hand = (dh.max(0) as usize).min(rest.len());
            if to_hand == rest.len() {
                notes.push(alloc::format!("player {}: seen going into the hand: {}", pid, rest.join(", ")));
                self.in_hand.entry(*pid).or_default().extend(rest);
            } else if to_hand > 0 {
                notes.push(alloc::format!("player {}: {} of these went into the hand, the others into the deck: {}", pid, to_hand, rest.join(", ")));
                self.groups.push((*pid, rest, to_hand));
            } else if dl > 0 {
                notes.push(alloc::format!("player {}: seen going into the deck: {}", pid, rest.join(", ")));
                self.in_deck.entry(*pid).or_default().extend(rest);
            } else {
                notes.push(alloc::format!("player {}: left view, place unknown (hand {} -> {}, deck {} -> {}): {}", pid, za.hand, zb.hand, za.library, zb.library, rest.join(", ")));
            }
        }
        notes
    }
}

pub struct HiddenToGame<'s> {
    s: &'s Schema,
    picker: Picker,
    next_id: u64,
    pub invented: u32,
    /// Hand cards placed from what was seen during the battle.
    pub placed: u32,
    knowledge: Knowledge,
    seen: BTreeMap<u64, Vec<Card>>,
    deck_cards: BTreeMap<u64, Vec<String>>,
    remaining: BTreeMap<u64, Vec<String>>,
    unseen: BTreeMap<u64, Vec<(u64, String)>>,
    control: BTreeMap<u64, Vec<(u64, String)>>,
    /// Cards chosen for the face-down cards on the field, before any other
    /// guess: the hand and the library could otherwise take every Pokémon.
    face_down_cards: BTreeMap<u64, Vec<Vec<Field>>>,
    /// Hand cards revealed to the viewer (an opponent's hand shown by an
    /// effect), by owner: they are in that hand, not guessed.
    revealed: BTreeMap<u64, Vec<(u64, Vec<u8>)>>,
    owner: u64,
    in_store: bool,
}

impl<'s> HiddenToGame<'s> {
    pub fn new(s: &'s Schema, picker: Picker) -> HiddenToGame<'s> {
        HiddenToGame {
            s,
            picker,
            next_id: 900_000,
            invented: 0,
            placed: 0,
            knowledge: Knowledge::default(),
            seen: BTreeMap::new(),
            deck_cards: BTreeMap::new(),
            remaining: BTreeMap::new(),
            unseen: BTreeMap::new(),
            control: BTreeMap::new(),
            face_down_cards: BTreeMap::new(),
            revealed: BTreeMap::new(),
            owner: 0,
            in_store: false,
        }
    }

    /// Guesses with what following the battle told the viewer.
    pub fn with_knowledge(mut self, knowledge: Knowledge) -> Self {
        self.knowledge = knowledge;
        self
    }

    fn f(&self, kind: &str, name: &str) -> Result<u32> {
        self.s.number(kind, name)
    }

    /// Rewrites each field of a hidden message under the full message's
    /// numbering, recursing into sub-messages.
    fn walk(&mut self, buf: &[u8], htype: &str) -> Result<Vec<Field>> {
        if self.in_store {
            if let Some(out) = self.store_special(buf, htype)? {
                return Ok(out);
            }
        }
        let ftype = match htype.strip_prefix("Hidden") {
            Some(rest) if self.s.contains(rest) => rest,
            _ => htype,
        };
        let fields = parse(buf)?;
        if let Some(out) = self.special(htype, ftype, &fields)? {
            return Ok(out);
        }
        let mut out = Vec::new();
        for fld in &fields {
            let Some(hd) = self.s.by_number(htype, fld.n).cloned() else { continue };
            let Some(target) = self.s.by_name(ftype, &hd.name).map(|t| t.number) else { continue };
            if hd.message && fld.wt == 2 {
                let inner = self.walk(&fld.data, &hd.type_name)?;
                out.push(bytes(target, encode(&inner)));
            } else {
                out.push(fld.renumbered(target));
            }
        }
        Ok(out)
    }

    fn card_fields(&self, id: u64, controller: u64, master: &str) -> Result<Vec<Field>> {
        Ok(vec![
            msg(self.f("Card", "id")?, &[int(self.f("CardId", "value")?, id)]),
            msg(self.f("Card", "controller")?, &[int(self.f("PlayerId", "value")?, controller)]),
            msg(self.f("Card", "master_card_id")?, &[bytes(self.f("MasterCardId", "value")?, master.as_bytes().to_vec())]),
            bytes(self.f("Card", "view_info")?, self.view_info()?),
        ])
    }

    fn view_info(&self) -> Result<Vec<u8>> {
        Ok(encode(&[msg(self.f("CardViewInfo", "card_skin_id")?, &[]), msg(self.f("CardViewInfo", "card_frame_id")?, &[])]))
    }

    fn read_card(&self, fields: &[Field]) -> Result<Card> {
        Ok(Card {
            id: num(&sub(fields, self.f("Card", "id")?), 1),
            controller: num(&sub(fields, self.f("Card", "controller")?), 1),
            master: text(&sub(fields, self.f("Card", "master_card_id")?), 1),
        })
    }

    /// Cards the viewer cannot see.
    fn guess(&mut self, owner: u64, count: u64) -> Result<Vec<Vec<Field>>> {
        self.guess_where(owner, count, |_| true)
    }

    /// Cards the viewer cannot see, among those `fits` accepts when any
    /// does: a face-down card on the field is a Pokémon.
    fn guess_where(&mut self, owner: u64, count: u64, fits: fn(&str) -> bool) -> Result<Vec<Vec<Field>>> {
        let mut out = Vec::new();
        for _ in 0..count {
            let unseen: Vec<usize> = self.unseen.get(&owner).map_or(Vec::new(), |v| {
                let all: Vec<usize> = (0..v.len()).collect();
                let fitting: Vec<usize> = all.iter().copied().filter(|i| fits(&v[*i].1)).collect();
                if fitting.is_empty() { all } else { fitting }
            });
            if !unseen.is_empty() {
                // A real card of this player whose place is unknown.
                let index = unseen[self.picker.pick(unseen.len())];
                let (id, master) = self.unseen.get_mut(&owner).unwrap().remove(index);
                out.push(self.card_fields(id, owner, &master)?);
                continue;
            }
            let pool: Vec<usize> = self.remaining.get(&owner).map_or(Vec::new(), |v| {
                let all: Vec<usize> = (0..v.len()).collect();
                let fitting: Vec<usize> = all.iter().copied().filter(|i| fits(&v[*i])).collect();
                if fitting.is_empty() { all } else { fitting }
            });
            let master = if !pool.is_empty() {
                let index = pool[self.picker.pick(pool.len())];
                self.remaining.get_mut(&owner).unwrap().remove(index)
            } else {
                let mut known: Vec<String> = self.seen.get(&owner).map(|v| v.iter().map(|c| c.master.clone()).collect()).unwrap_or_default();
                known.extend(self.deck_cards.get(&owner).cloned().unwrap_or_default());
                if known.is_empty() {
                    known = self.seen.values().flatten().map(|c| c.master.clone()).collect();
                }
                if known.is_empty() {
                    return Err(String::from("no card to guess from"));
                }
                let fitting: Vec<usize> = (0..known.len()).filter(|i| fits(&known[*i])).collect();
                let index = if fitting.is_empty() { self.picker.pick(known.len()) } else { fitting[self.picker.pick(fitting.len())] };
                known.swap_remove(index)
            };
            self.invented += 1;
            let id = self.next_id;
            self.next_id += 1;
            out.push(self.card_fields(id, owner, &master)?);
        }
        Ok(out)
    }

    fn read_control(&mut self, store: &[u8]) -> Result<()> {
        let players = sub(&parse(store)?, self.f("HiddenStore", "players")?);
        for name in ["player1", "player2"] {
            let Some(pf) = get(&players, self.f("HiddenPlayers", name)?) else { continue };
            let pl = parse(&pf.data)?;
            let pid = num(&sub(&pl, self.f("HiddenPlayer", "id")?), 1);
            let ctl = sub(&pl, self.f("HiddenPlayer", "control")?);
            let card_id = self.f("CardIdRelation", "card_id")?;
            let master_id = self.f("CardIdRelation", "master_card_id")?;
            let mut list = Vec::new();
            for c in all(&ctl, self.f("Control", "cards")?) {
                let r = parse(&c.data)?;
                list.push((num(&sub(&r, card_id), 1), text(&sub(&r, master_id), 1)));
            }
            self.control.insert(pid, list);
        }
        Ok(())
    }

    fn special(&mut self, htype: &str, ftype: &str, h: &[Field]) -> Result<Option<Vec<Field>>> {
        Ok(Some(match htype {
            "HiddenRandom" => vec![int(self.f(ftype, "state1")?, 0x9e37_79b9_7f4a_7c15), int(self.f(ftype, "state2")?, 0x2545_f491_4f6c_dd1d)],
            "HiddenRandomSpecification" => vec![int(self.f(ftype, "seed")?, 12345)],
            "HiddenCePreemptionStack" | "HiddenLogicState_Common" => Vec::new(),
            "HiddenCardStore" => match get(h, self.f(htype, "last_published_card_id")?) {
                Some(last) => vec![last.renumbered(self.f(ftype, "last_published_card_id")?)],
                None => Vec::new(),
            },
            "HiddenActionRequirement" => {
                let mut out = Vec::new();
                for name in ["expected_actions", "action_requirement_id", "action_required_count_in_this_turn", "cause_logic"] {
                    let hn = self.f(htype, name)?;
                    let fnum = self.f(ftype, name)?;
                    let kind = self.s.by_number(htype, hn).cloned().ok_or_else(|| alloc::format!("missing field {}.{}", htype, name))?;
                    let items: Vec<Field> = all(h, hn).cloned().collect();
                    for x in items {
                        let mut y = x.renumbered(fnum);
                        if kind.message {
                            y.data = encode(&self.walk(&x.data, &kind.type_name)?);
                        }
                        out.push(y);
                    }
                }
                out
            }
            _ => return Ok(None),
        }))
    }

    /// Zones that need their owner, inside the store.
    fn store_special(&mut self, buf: &[u8], htype: &str) -> Result<Option<Vec<Field>>> {
        let id_name = match htype {
            "HiddenPlayer" => Some("id"),
            "HiddenPlayerField" => Some("owner_id"),
            "HiddenActiveField" | "HiddenBenchField" => Some("owner"),
            _ => None,
        };
        if let Some(id_name) = id_name {
            let fields = parse(buf)?;
            if let Some(idf) = get(&fields, self.f(htype, id_name)?) {
                self.owner = num(&parse(&idf.data)?, 1);
            }
            return Ok(None);
        }
        let owner = self.owner;
        Ok(Some(match htype {
            "HiddenHand" => self.hand(&parse(buf)?, owner)?,
            "HiddenLibrary" => self.library(&parse(buf)?, owner)?,
            "HiddenFaceDownCard" => self.face_down(&parse(buf)?, owner)?,
            "HiddenHandRevealment" => {
                let h = parse(buf)?;
                let Some(public) = get(&h, self.f("HiddenHandRevealment", "public")?) else { return Ok(Some(Vec::new())) };
                let card_id = self.f("Card", "id")?;
                let target = self.f("HandRevealment", "cards")?;
                let mut out = Vec::new();
                for c in all(&parse(&public.data)?, self.f("EmbodiedHandRevealment", "cards")?) {
                    let id = get(&parse(&c.data)?, card_id).map(|f| f.data.clone()).unwrap_or_default();
                    out.push(bytes(target, id));
                }
                out
            }
            "HiddenLibraryRevealment" => {
                let h = parse(buf)?;
                let cards = self.f("LibraryRevealment", "cards")?;
                let mut out: Vec<Field> = all(&h, self.f("HiddenLibraryRevealment", "public_cards")?).map(|c| bytes(cards, c.data.clone())).collect();
                let viewers = self.f("LibraryRevealment", "viewer_player_ids")?;
                for v in all(&h, self.f("HiddenLibraryRevealment", "viewer_player_ids")?) {
                    out.push(v.renumbered(viewers));
                }
                out
            }
            _ => return Ok(None),
        }))
    }

    fn hand(&mut self, h: &[Field], owner: u64) -> Result<Vec<Field>> {
        let public: Vec<Field> = all(h, self.f("HiddenHand", "public_cards")?).cloned().collect();
        let mut cards = Vec::new();
        let mut ids = BTreeSet::new();
        for x in &public {
            let card = self.walk(&x.data, "Card")?;
            ids.insert(self.read_card(&card)?.id);
            cards.push(encode(&card));
        }
        for (id, data) in self.revealed.get(&owner).cloned().unwrap_or_default() {
            if ids.insert(id) {
                cards.push(encode(&self.walk(&data, "Card")?));
            }
        }
        let count = num(h, self.f("HiddenHand", "count")?);
        let need = count.saturating_sub(cards.len() as u64) as usize;
        for c in self.pick_hand(owner, need)? {
            cards.push(encode(&c));
        }
        let n = self.f("Hand", "cards")?;
        Ok(cards.into_iter().map(|v| bytes(n, v)).collect())
    }

    /// The hidden cards of a hand: those seen going into it first, then
    /// at random among the others, the cards seen going back into the deck
    /// last.
    fn pick_hand(&mut self, owner: u64, need: usize) -> Result<Vec<Vec<Field>>> {
        let mut out = Vec::new();
        let mut wanted: Vec<String> = self.knowledge.in_hand.get(&owner).cloned().unwrap_or_default();
        let mut barred: Vec<String> = self.knowledge.in_deck.get(&owner).cloned().unwrap_or_default();
        for (o, masters, to_hand) in self.knowledge.groups.clone() {
            if o != owner {
                continue;
            }
            let mut group = masters;
            for _ in 0..to_hand.min(group.len()) {
                let i = self.picker.pick(group.len());
                wanted.push(group.remove(i));
            }
            barred.extend(group);
        }
        for m in wanted {
            if out.len() >= need {
                break;
            }
            let Some(list) = self.unseen.get_mut(&owner) else { break };
            if let Some(i) = list.iter().position(|(_, master)| *master == m) {
                let (id, master) = list.remove(i);
                out.push(self.card_fields(id, owner, &master)?);
                self.placed += 1;
            }
        }
        while out.len() < need {
            let Some(list) = self.unseen.get(&owner) else { break };
            let mut left_barred = barred.clone();
            let allowed: Vec<usize> = (0..list.len()).filter(|i| !take(Some(&mut left_barred), &list[*i].1)).collect();
            if allowed.is_empty() {
                break;
            }
            let i = allowed[self.picker.pick(allowed.len())];
            let (id, master) = self.unseen.get_mut(&owner).unwrap().remove(i);
            out.push(self.card_fields(id, owner, &master)?);
        }
        let rest = need - out.len();
        out.extend(self.guess(owner, rest as u64)?);
        Ok(out)
    }

    fn library(&mut self, h: &[Field], owner: u64) -> Result<Vec<Field>> {
        let count = num(h, self.f("HiddenLibrary", "count")?);
        let n = self.f("Library", "cards")?;
        Ok(self.guess(owner, count)?.iter().map(|c| msg(n, c)).collect())
    }

    fn face_down(&mut self, h: &[Field], owner: u64) -> Result<Vec<Field>> {
        let t = "HiddenFaceDownCard";
        let target = self.f("FaceDownCard", "card")?;
        let public = get(h, self.f(t, "public")?).cloned();
        if num(h, self.f(t, "has_public")?) != 0 {
            if let Some(public) = public {
                return Ok(vec![bytes(target, encode(&self.walk(&public.data, "Card")?))]);
            }
        }
        if num(h, self.f(t, "has_face_down_card")?) != 0 {
            let reserved = self.face_down_cards.get_mut(&owner).and_then(|v| v.pop());
            let card = match reserved {
                Some(card) => card,
                None => self.guess_where(owner, 1, is_pokemon)?.remove(0),
            };
            return Ok(vec![msg(target, &card)]);
        }
        Ok(Vec::new())
    }

    /// After `convert`: the ids of the hand cards revealed to the viewer,
    /// by owner.
    pub fn revealed_ids(&self) -> BTreeMap<u64, Vec<u64>> {
        self.revealed.iter().map(|(owner, cards)| (*owner, cards.iter().map(|(id, _)| *id).collect())).collect()
    }

    /// The hand cards an effect revealed to the viewer, by owner.
    fn collect_revealed(&mut self, buf: &[u8], kind: &str) -> Result<()> {
        let Some(fs) = self.s.fields(kind).map(|f| f.to_vec()) else { return Ok(()) };
        let Ok(fields) = parse(buf) else { return Ok(()) };
        if kind == "HiddenHandRevealment" {
            let Some(public) = get(&fields, self.f(kind, "public")?) else { return Ok(()) };
            for c in all(&parse(&public.data)?, self.f("EmbodiedHandRevealment", "cards")?) {
                let card = self.read_card(&parse(&c.data)?)?;
                if !card.master.is_empty() {
                    self.revealed.entry(card.controller).or_default().push((card.id, c.data.clone()));
                }
            }
            return Ok(());
        }
        for fld in &fields {
            if let Some(d) = fs.iter().find(|d| d.number == fld.n) {
                if d.message && fld.wt == 2 {
                    self.collect_revealed(&fld.data, &d.type_name)?;
                }
            }
        }
        Ok(())
    }

    /// The face-down cards of each player's field the viewer cannot see.
    fn count_face_down(&self, buf: &[u8], kind: &str, owner: u64, into: &mut BTreeMap<u64, u64>) -> Result<()> {
        let Some(fs) = self.s.fields(kind) else { return Ok(()) };
        let Ok(fields) = parse(buf) else { return Ok(()) };
        let mut owner = owner;
        let id_name = match kind {
            "HiddenPlayer" => Some("id"),
            "HiddenPlayerField" => Some("owner_id"),
            "HiddenActiveField" | "HiddenBenchField" => Some("owner"),
            _ => None,
        };
        if let Some(id_name) = id_name {
            if let Some(idf) = get(&fields, self.f(kind, id_name)?) {
                owner = num(&parse(&idf.data)?, 1);
            }
        }
        if kind == "HiddenFaceDownCard" {
            if num(&fields, self.f(kind, "has_face_down_card")?) != 0 && num(&fields, self.f(kind, "has_public")?) == 0 {
                *into.entry(owner).or_default() += 1;
            }
            return Ok(());
        }
        for fld in &fields {
            if let Some(d) = fs.iter().find(|d| d.number == fld.n) {
                if d.message && fld.wt == 2 {
                    self.count_face_down(&fld.data, &d.type_name, owner, into)?;
                }
            }
        }
        Ok(())
    }

    /// Every visible card of a tree.
    fn collect(&self, buf: &[u8], kind: &str, into: &mut Vec<Card>) -> Result<()> {
        let Some(fs) = self.s.fields(kind) else { return Ok(()) };
        let Ok(fields) = parse(buf) else { return Ok(()) };
        if kind == "Card" {
            let c = self.read_card(&fields)?;
            if !c.master.is_empty() {
                into.push(c);
            }
            return Ok(());
        }
        for fld in &fields {
            if let Some(d) = fs.iter().find(|d| d.number == fld.n) {
                if d.message && fld.wt == 2 {
                    self.collect(&fld.data, &d.type_name, into)?;
                }
            }
        }
        Ok(())
    }

    pub fn convert(&mut self, hidden: &[u8]) -> Result<Vec<u8>> {
        let hg = parse(hidden)?;
        let store_buf = get(&hg, self.f("HiddenGame", "store")?).ok_or("no store")?.data.clone();
        // 1. What is visible.
        let mut visible = Vec::new();
        self.collect(&store_buf, "HiddenStore", &mut visible)?;
        let visible_ids: BTreeSet<u64> = visible.iter().map(|c| c.id).collect();
        let visible_masters: Vec<String> = visible.iter().map(|c| c.master.clone()).collect();
        for c in visible {
            self.seen.entry(c.controller).or_default().push(c);
        }
        self.read_control(&store_buf)?;
        for (pid, list) in &self.control {
            let left = list.iter().filter(|(id, m)| !visible_ids.contains(id) && !m.is_empty()).cloned().collect();
            self.unseen.insert(*pid, left);
        }
        // 2. Decks of the origin.
        let origin = sub(&hg, self.f("HiddenGame", "origin")?);
        let matched = sub(&origin, self.f("HiddenOrigin", "match")?);
        let master_card_id = self.f("OriginCard", "master_card_id")?;
        let mut players = Vec::new();
        for name in ["player1", "player2"] {
            let Some(fld) = get(&matched, self.f("HiddenMatch", name)?).cloned() else { continue };
            let op = parse(&fld.data)?;
            let pid = num(&sub(&op, self.f("HiddenOriginPlayer", "battle_player_id")?), 1);
            let deck = sub(&op, self.f("HiddenOriginPlayer", "deck")?);
            if num(&deck, self.f("HiddenDeck", "has_public")?) != 0 {
                let mut masters = Vec::new();
                for c in all(&deck, self.f("HiddenDeck", "cards")?) {
                    masters.push(text(&sub(&parse(&c.data)?, master_card_id), 1));
                }
                let mut rest = masters.clone();
                for c in self.seen.get(&pid).map(|v| v.as_slice()).unwrap_or(&[]) {
                    if let Some(i) = rest.iter().position(|m| *m == c.master) {
                        rest.remove(i);
                    }
                }
                self.deck_cards.insert(pid, masters);
                self.remaining.insert(pid, rest);
            }
            players.push((fld, pid, deck));
        }
        self.collect_revealed(&store_buf, "HiddenStore")?;
        // Face-down cards on the field are Pokémon: chosen first.
        let mut face_down = BTreeMap::new();
        self.count_face_down(&store_buf, "HiddenStore", 0, &mut face_down)?;
        for (owner, count) in face_down {
            let cards = self.guess_where(owner, count, is_pokemon)?;
            self.face_down_cards.insert(owner, cards);
        }
        // 3. Origin rewrite: hidden decks get guessed cards.
        let mut new_match = Vec::new();
        let player1 = self.f("HiddenMatch", "player1")?;
        for (fld, pid, deck) in &players {
            let op = parse(&fld.data)?;
            let mut out = Vec::new();
            for x in &op {
                if x.n == self.f("HiddenOriginPlayer", "deck")? {
                    let deck_cards = self.f("Deck", "cards")?;
                    let mut d = Vec::new();
                    let mut cards: Vec<Field> = all(deck, self.f("HiddenDeck", "cards")?).cloned().collect();
                    if num(deck, self.f("HiddenDeck", "has_public")?) == 0 {
                        let ctl: Vec<String> = self.control.get(pid).map(|l| l.iter().map(|(_, m)| m.clone()).filter(|m| !m.is_empty()).collect()).unwrap_or_default();
                        let known = if !ctl.is_empty() { ctl } else { self.seen.get(pid).map(|v| v.iter().map(|c| c.master.clone()).collect()).unwrap_or_default() };
                        let pool = if !known.is_empty() { known.clone() } else { visible_masters.clone() };
                        cards.clear();
                        if !pool.is_empty() {
                            for i in 0..core::cmp::max(20, known.len()) {
                                let master = if i < known.len() { &known[i] } else { &pool[i % pool.len()] };
                                cards.push(msg(deck_cards, &[
                                    bytes(master_card_id, encode(&[bytes(self.f("MasterCardId", "value")?, master.as_bytes().to_vec())])),
                                    bytes(self.f("OriginCard", "view_info")?, self.view_info()?),
                                ]));
                            }
                        }
                    }
                    for c in &cards {
                        d.push(c.renumbered(deck_cards));
                    }
                    for e in all(deck, self.f("HiddenDeck", "energy_types")?) {
                        d.push(e.renumbered(self.f("Deck", "energy_types")?));
                    }
                    if let Some(supply) = get(deck, self.f("HiddenDeck", "supply")?) {
                        d.push(supply.renumbered(self.f("Deck", "supply")?));
                    }
                    out.push(bytes(self.f("OriginPlayer", "deck")?, encode(&d)));
                } else if let Some(hd) = self.s.by_number("HiddenOriginPlayer", x.n) {
                    if let Some(t) = self.s.by_name("OriginPlayer", &hd.name) {
                        out.push(x.renumbered(t.number));
                    }
                }
            }
            let side = if fld.n == player1 { "player1" } else { "player2" };
            new_match.push(bytes(self.f("Match", side)?, encode(&out)));
        }
        let mut new_origin = Vec::new();
        for x in &origin {
            let Some(name) = self.s.by_number("HiddenOrigin", x.n).map(|d| d.name.clone()) else { continue };
            match name.as_str() {
                "match" => new_origin.push(bytes(self.f("Origin", "match")?, encode(&new_match))),
                "random" => {
                    let random = self.walk(&x.data, "HiddenRandomSpecification")?;
                    new_origin.push(bytes(self.f("Origin", "random")?, encode(&random)));
                }
                _ => {
                    if let Some(t) = self.s.by_name("Origin", &name) {
                        new_origin.push(x.renumbered(t.number));
                    }
                }
            }
        }
        // 4. Store: generic walk with the owner-aware zones.
        self.in_store = true;
        let store = self.walk(&store_buf, "HiddenStore");
        self.in_store = false;
        let mut game = vec![bytes(self.f("Game", "origin")?, encode(&new_origin)), bytes(self.f("Game", "store")?, encode(&store?))];
        if let Some(meta) = get(&hg, self.f("HiddenGame", "meta")?) {
            game.push(meta.renumbered(self.f("Game", "meta")?));
        }
        self.fill(&encode(&game), "Game", &mut Vec::new())
    }

    /// Like the game's own serializer: every singular sub-message is
    /// present, even empty (oneof members excepted).
    fn fill(&self, buf: &[u8], kind: &str, stack: &mut Vec<String>) -> Result<Vec<u8>> {
        let Some(fs) = self.s.fields(kind) else { return Ok(buf.to_vec()) };
        let fields = parse(buf)?;
        stack.push(String::from(kind));
        let mut out = Vec::new();
        for f in &fields {
            match fs.iter().find(|d| d.number == f.n) {
                Some(d) if d.message && f.wt == 2 => out.push(bytes(f.n, self.fill(&f.data, &d.type_name, stack)?)),
                _ => out.push(f.clone()),
            }
        }
        for d in fs {
            if !d.message || d.repeated || d.oneof || pb::get(&fields, d.number).is_some() || stack.contains(&d.type_name) {
                continue;
            }
            out.push(bytes(d.number, self.fill(&[], &d.type_name, stack)?));
        }
        stack.pop();
        Ok(encode(&out))
    }
}
