//! Transient native control facts checked again immediately before dispatch.
//! Focus is deliberately excluded because reading a tree may change it.

use nexus_cua_protocol::{AccessibilityRangeValue, ScreenRect};
use sha2::{Digest, Sha256};

pub(crate) struct ControlIdentity<'a> {
    pub role: &'a str,
    pub name: &'a str,
    pub value: Option<&'a str>,
    pub range: Option<AccessibilityRangeValue>,
    pub flags: u8,
    pub selected: Option<bool>,
    pub checked: Option<bool>,
    pub expanded: Option<bool>,
    pub bounds: Option<ScreenRect>,
}

impl ControlIdentity<'_> {
    pub(crate) fn signature(&self) -> [u8; 32] {
        let mut digest = Sha256::new();
        for field in [Some(self.role), Some(self.name), self.value] {
            digest.update([u8::from(field.is_some())]);
            if let Some(text) = field {
                digest.update(text.len().to_be_bytes());
                digest.update(text.as_bytes());
            }
        }
        digest.update([self.flags]);
        // A mixed or unreadable state must never be treated as "off".
        for fact in [self.selected, self.checked, self.expanded] {
            digest.update([fact.map_or(2, u8::from)]);
        }
        digest.update([u8::from(self.range.is_some())]);
        if let Some(range) = self.range {
            digest.update(range.value.to_be_bytes());
            digest.update(range.minimum.to_be_bytes());
            digest.update(range.maximum.to_be_bytes());
            digest.update([u8::from(range.read_only)]);
        }
        if let Some(bounds) = self.bounds {
            for value in [bounds.x, bounds.y, bounds.width, bounds.height] {
                digest.update(value.to_be_bytes());
            }
        }
        digest.finalize().into()
    }
}
