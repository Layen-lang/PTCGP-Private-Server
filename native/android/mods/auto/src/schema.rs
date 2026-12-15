//! The battle protobuf messages: field numbers, names and types by message
//! name. Read from the game's own descriptors at run time (see
//! `game::load_schema`), so that the conversion follows the installed game.

use alloc::collections::BTreeMap;
use alloc::string::String;
use alloc::vec::Vec;

#[derive(Clone, Debug)]
pub struct FieldDef {
    pub number: u32,
    pub name: String,
    /// The message type name, for message fields.
    pub type_name: String,
    pub repeated: bool,
    pub message: bool,
    pub oneof: bool,
}

#[derive(Default)]
pub struct Schema {
    /// Fields of each message, sorted by number.
    types: BTreeMap<String, Vec<FieldDef>>,
}

impl Schema {
    pub fn insert(&mut self, name: String, mut fields: Vec<FieldDef>) {
        fields.sort_by_key(|f| f.number);
        self.types.insert(name, fields);
    }

    pub fn contains(&self, name: &str) -> bool {
        self.types.contains_key(name)
    }

    pub fn len(&self) -> usize {
        self.types.len()
    }

    pub fn fields(&self, name: &str) -> Option<&[FieldDef]> {
        self.types.get(name).map(|v| v.as_slice())
    }

    pub fn by_number(&self, name: &str, number: u32) -> Option<&FieldDef> {
        self.fields(name)?.iter().find(|f| f.number == number)
    }

    pub fn by_name(&self, name: &str, field: &str) -> Option<&FieldDef> {
        self.fields(name)?.iter().find(|f| f.name == field)
    }

    /// The number of a field, or an error naming what is missing.
    pub fn number(&self, name: &str, field: &str) -> Result<u32, String> {
        match self.types.get(name) {
            None => Err(alloc::format!("missing message {}", name)),
            Some(fields) => fields
                .iter()
                .find(|f| f.name == field)
                .map(|f| f.number)
                .ok_or_else(|| alloc::format!("missing field {}.{}", name, field)),
        }
    }
}
