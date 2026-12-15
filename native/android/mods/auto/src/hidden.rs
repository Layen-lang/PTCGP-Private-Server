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

pub struct HiddenToGame<'s> {
    s: &'s Schema,
    picker: Picker,
    next_id: u64,
    pub invented: u32,
    seen: BTreeMap<u64, Vec<Card>>,
    deck_cards: BTreeMap<u64, Vec<String>>,
    remaining: BTreeMap<u64, Vec<String>>,
    unseen: BTreeMap<u64, Vec<(u64, String)>>,
    control: BTreeMap<u64, Vec<(u64, String)>>,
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
            seen: BTreeMap::new(),
            deck_cards: BTreeMap::new(),
            remaining: BTreeMap::new(),
            unseen: BTreeMap::new(),
            control: BTreeMap::new(),
            owner: 0,
            in_store: false,
        }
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
        for x in &public {
            cards.push(encode(&self.walk(&x.data, "Card")?));
        }
        let count = num(h, self.f("HiddenHand", "count")?);
        for c in self.guess(owner, count.saturating_sub(public.len() as u64))? {
            cards.push(encode(&c));
        }
        let n = self.f("Hand", "cards")?;
        Ok(cards.into_iter().map(|v| bytes(n, v)).collect())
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
            let card = self.guess_where(owner, 1, is_pokemon)?.remove(0);
            return Ok(vec![msg(target, &card)]);
        }
        Ok(Vec::new())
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
