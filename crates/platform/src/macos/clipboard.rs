//! Serialized macOS clipboard actor backed by `NSPasteboard`. Hosts read and
//! write plain text; a paste borrows the clipboard and returns every format.

use std::sync::mpsc::{Receiver, RecvTimeoutError, SyncSender, TrySendError, sync_channel};
use std::thread;
use std::time::{Duration, Instant};

use nexus_cua_protocol::{ActionEffectStatus, ActionEvidenceKind, SensitiveText};
use nexus_cua_runtime::{
    DriverClipboardSnapshot, DriverClipboardWriteOutput, DriverError, DriverErrorKind,
};
use objc2::rc::Retained;
use objc2::runtime::ProtocolObject;
use objc2_app_kit::{NSPasteboard, NSPasteboardItem, NSPasteboardTypeString, NSPasteboardWriting};
use objc2_foundation::{NSArray, NSData, NSString};
use tokio::sync::oneshot;
use zeroize::Zeroizing;

const COMMAND_CAPACITY: usize = 8;
/// Applications read the clipboard some time after the shortcut arrives.
pub(super) const PASTE_READ_WINDOW: Duration = Duration::from_millis(1500);
/// Returns the clipboard even when the paste that borrowed it was abandoned.
const ABANDONED_PASTE: Duration = Duration::from_secs(10);
/// Formats are listed richest first, so only redundant copies are left out.
const MAX_BORROWED_BYTES: usize = 256 << 20;
/// Convention honored by clipboard managers: do not record this content.
const TRANSIENT_TYPE: &str = "org.nspasteboard.TransientType";

#[derive(Clone)]
pub(super) struct ClipboardActor {
    sender: SyncSender<ClipboardCommand>,
}

impl ClipboardActor {
    pub(super) fn spawn() -> Result<Self, DriverError> {
        let (sender, receiver) = sync_channel(COMMAND_CAPACITY);
        let (ready, ready_receiver) = sync_channel(1);
        thread::Builder::new()
            .name("nexus-cua-macos-clipboard".to_owned())
            .spawn(move || {
                let state = ClipboardState::new();
                let _ = ready.send(());
                state.run(&receiver);
            })
            .map_err(|_| clipboard_failure("failed to create macOS clipboard actor"))?;
        ready_receiver
            .recv()
            .map_err(|_| clipboard_failure("macOS clipboard actor stopped during startup"))?;
        Ok(Self { sender })
    }

    pub(super) async fn read(
        &self,
        max_text_bytes: usize,
    ) -> Result<DriverClipboardSnapshot, DriverError> {
        let (reply, receiver) = oneshot::channel();
        self.try_send(
            ClipboardCommand::Read {
                max_text_bytes,
                reply,
            },
            false,
        )?;
        receiver.await.map_err(actor_stopped)?
    }

    pub(super) async fn write(
        &self,
        expected_change_marker: String,
        text: SensitiveText,
        max_text_bytes: usize,
    ) -> Result<DriverClipboardWriteOutput, DriverError> {
        let (reply, receiver) = oneshot::channel();
        self.try_send(
            ClipboardCommand::Write {
                expected_change_marker,
                text,
                max_text_bytes,
                reply,
            },
            true,
        )?;
        receiver.await.map_err(actor_stopped)?
    }

    /// Puts `text` on the clipboard for one paste and keeps the user's content.
    pub(super) async fn lend(&self, text: SensitiveText) -> Result<(), DriverError> {
        let (reply, receiver) = oneshot::channel();
        self.try_send(ClipboardCommand::Lend { text, reply }, true)?;
        receiver.await.map_err(actor_stopped)?
    }

    /// Schedules the return of the user's content. A lost request is covered
    /// by the deadline set when the clipboard was borrowed.
    pub(super) fn give_back_after(&self, delay: Duration) {
        let _ = self.sender.try_send(ClipboardCommand::GiveBack { delay });
    }

    fn try_send(&self, command: ClipboardCommand, mutation: bool) -> Result<(), DriverError> {
        self.sender.try_send(command).map_err(|error| {
            let driver_error = match error {
                TrySendError::Full(_) => {
                    DriverError::new(DriverErrorKind::Busy, "macOS clipboard actor is busy")
                        .retryable("retry_with_backoff")
                }
                TrySendError::Disconnected(_) => actor_stopped(()),
            };
            if mutation {
                driver_error.mutation_not_dispatched()
            } else {
                driver_error
            }
        })
    }
}

enum ClipboardCommand {
    Lend {
        text: SensitiveText,
        reply: oneshot::Sender<Result<(), DriverError>>,
    },
    GiveBack {
        delay: Duration,
    },
    Read {
        max_text_bytes: usize,
        reply: oneshot::Sender<Result<DriverClipboardSnapshot, DriverError>>,
    },
    Write {
        expected_change_marker: String,
        text: SensitiveText,
        max_text_bytes: usize,
        reply: oneshot::Sender<Result<DriverClipboardWriteOutput, DriverError>>,
    },
}

type Formats = Vec<(Retained<NSString>, Retained<NSData>)>;

struct Borrowed {
    items: Vec<Formats>,
    change_count: isize,
    due: Instant,
}

struct ClipboardState {
    pasteboard: Retained<NSPasteboard>,
    borrowed: Option<Borrowed>,
}

impl ClipboardState {
    fn new() -> Self {
        Self {
            pasteboard: NSPasteboard::generalPasteboard(),
            borrowed: None,
        }
    }

    fn run(mut self, receiver: &Receiver<ClipboardCommand>) {
        loop {
            let next = match &self.borrowed {
                Some(borrowed) => {
                    receiver.recv_timeout(borrowed.due.saturating_duration_since(Instant::now()))
                }
                None => receiver.recv().map_err(|_| RecvTimeoutError::Disconnected),
            };
            let command = match next {
                Ok(command) => command,
                Err(RecvTimeoutError::Timeout) => {
                    self.give_back();
                    continue;
                }
                Err(RecvTimeoutError::Disconnected) => {
                    self.give_back();
                    return;
                }
            };
            match command {
                ClipboardCommand::Lend { text, reply } => {
                    let _ = reply.send(self.lend(&text));
                }
                ClipboardCommand::GiveBack { delay } => {
                    if let Some(borrowed) = &mut self.borrowed {
                        borrowed.due = Instant::now() + delay;
                    }
                }
                ClipboardCommand::Read {
                    max_text_bytes,
                    reply,
                } => {
                    self.give_back();
                    let _ = reply.send(self.read(max_text_bytes));
                }
                ClipboardCommand::Write {
                    expected_change_marker,
                    text,
                    max_text_bytes,
                    reply,
                } => {
                    self.give_back();
                    let _ = reply.send(self.write(&expected_change_marker, &text, max_text_bytes));
                }
            }
        }
    }

    fn lend(&mut self, text: &SensitiveText) -> Result<(), DriverError> {
        let current = self.pasteboard.changeCount();
        // A second paste before the return still owes the first content.
        let items = match self.borrowed.take() {
            Some(borrowed) if borrowed.change_count == current => borrowed.items,
            _ => self.snapshot()?,
        };
        self.pasteboard.clearContents();
        let string_type = unsafe { NSPasteboardTypeString };
        let written = self
            .pasteboard
            .setString_forType(&NSString::from_str(text.expose()), string_type);
        self.pasteboard
            .setString_forType(&NSString::from_str(""), &NSString::from_str(TRANSIENT_TYPE));
        self.borrowed = Some(Borrowed {
            items,
            change_count: self.pasteboard.changeCount(),
            due: Instant::now() + ABANDONED_PASTE,
        });
        if !written {
            self.give_back();
            return Err(
                clipboard_failure("macOS clipboard rejected the text to paste")
                    .mutation_not_dispatched(),
            );
        }
        Ok(())
    }

    fn snapshot(&self) -> Result<Vec<Formats>, DriverError> {
        let mut remaining = MAX_BORROWED_BYTES;
        let mut offered = false;
        let mut items = Vec::new();
        for item in self.pasteboard.pasteboardItems().iter().flatten() {
            let mut formats = Formats::new();
            for kind in item.types() {
                offered = true;
                if let Some(data) = item.dataForType(&kind)
                    && data.len() <= remaining
                {
                    remaining -= data.len();
                    formats.push((kind, data));
                }
            }
            if !formats.is_empty() {
                items.push(formats);
            }
        }
        if offered && items.is_empty() {
            // Replacing content that cannot be read would destroy it.
            return Err(DriverError::new(
                DriverErrorKind::Unsupported,
                "macOS clipboard content cannot be preserved",
            )
            .mutation_not_dispatched());
        }
        Ok(items)
    }

    /// Never replaces something that was copied after the text was lent.
    fn give_back(&mut self) {
        let Some(borrowed) = self.borrowed.take() else {
            return;
        };
        if self.pasteboard.changeCount() != borrowed.change_count {
            return;
        }
        self.pasteboard.clearContents();
        let items = borrowed
            .items
            .iter()
            .map(|formats| {
                let item = NSPasteboardItem::new();
                for (kind, data) in formats {
                    item.setData_forType(data, kind);
                }
                ProtocolObject::<dyn NSPasteboardWriting>::from_retained(item)
            })
            .collect::<Vec<_>>();
        if !items.is_empty() {
            self.pasteboard
                .writeObjects(&NSArray::from_retained_slice(&items));
        }
    }

    fn read(&self, max_text_bytes: usize) -> Result<DriverClipboardSnapshot, DriverError> {
        let change_marker = marker(self.pasteboard.changeCount());
        let string_type = unsafe { NSPasteboardTypeString };
        let text = self
            .pasteboard
            .stringForType(string_type)
            .map(|value| Zeroizing::new(value.to_string()));
        if text
            .as_ref()
            .is_some_and(|value| value.len() > max_text_bytes)
        {
            return Err(DriverError::new(
                DriverErrorKind::Platform,
                "macOS clipboard text exceeds the configured byte bound",
            ));
        }
        Ok(DriverClipboardSnapshot {
            change_marker,
            text: text.map(|value| SensitiveText::new(value.as_str())),
        })
    }

    fn write(
        &self,
        expected_change_marker: &str,
        text: &SensitiveText,
        max_text_bytes: usize,
    ) -> Result<DriverClipboardWriteOutput, DriverError> {
        if text.expose().len() > max_text_bytes || text.expose().contains('\0') {
            return Err(DriverError::new(
                DriverErrorKind::Platform,
                "macOS clipboard text violates the configured bound",
            )
            .mutation_not_dispatched());
        }
        if marker(self.pasteboard.changeCount()) != expected_change_marker {
            return Err(DriverError::new(
                DriverErrorKind::StaleClipboard,
                "macOS clipboard changed after it was read",
            )
            .retryable("read_clipboard_again")
            .mutation_not_dispatched());
        }

        self.pasteboard.clearContents();
        let value = NSString::from_str(text.expose());
        let string_type = unsafe { NSPasteboardTypeString };
        if !self.pasteboard.setString_forType(&value, string_type) {
            return Err(
                clipboard_failure("macOS clipboard rejected text after replacement began")
                    .mutation_indeterminate(),
            );
        }
        let confirmed = self
            .pasteboard
            .stringForType(string_type)
            .is_some_and(|value| value.to_string() == text.expose());
        if !confirmed {
            return Err(clipboard_failure(
                "macOS clipboard read-back did not confirm the replacement",
            )
            .mutation_indeterminate());
        }
        Ok(DriverClipboardWriteOutput {
            change_marker: marker(self.pasteboard.changeCount()),
            effect_status: ActionEffectStatus::Confirmed,
            evidence_kind: ActionEvidenceKind::NativeReadback,
        })
    }
}

fn marker(change_count: isize) -> String {
    format!("macos:{change_count}")
}

fn clipboard_failure(message: &str) -> DriverError {
    DriverError::new(DriverErrorKind::Platform, message)
}

fn actor_stopped<T>(_: T) -> DriverError {
    clipboard_failure("macOS clipboard actor stopped unexpectedly")
}

#[cfg(test)]
mod tests {
    use super::*;

    // A private pasteboard, so tests never touch the user's clipboard.
    fn private() -> ClipboardState {
        ClipboardState {
            pasteboard: NSPasteboard::pasteboardWithUniqueName(),
            borrowed: None,
        }
    }

    fn data(state: &ClipboardState, kind: &str) -> Option<Vec<u8>> {
        state
            .pasteboard
            .dataForType(&NSString::from_str(kind))
            .map(|data| data.to_vec())
    }

    fn copy_picture(state: &ClipboardState) {
        state.pasteboard.clearContents();
        let item = NSPasteboardItem::new();
        for (kind, bytes) in [
            ("public.png", &b"\x89PNG\0picture"[..]),
            ("public.html", b"<b>x</b>"),
        ] {
            item.setData_forType(&NSData::with_bytes(bytes), &NSString::from_str(kind));
        }
        let second = NSPasteboardItem::new();
        second.setData_forType(
            &NSData::with_bytes(b"file:///tmp/a"),
            &NSString::from_str("public.file-url"),
        );
        assert!(
            state
                .pasteboard
                .writeObjects(&NSArray::from_retained_slice(&[
                    ProtocolObject::<dyn NSPasteboardWriting>::from_retained(item),
                    ProtocolObject::from_retained(second),
                ]))
        );
    }

    #[test]
    fn a_paste_returns_pictures_files_and_rich_text() {
        let mut state = private();
        copy_picture(&state);
        for text in ["first\n\tline", "second"] {
            state.lend(&SensitiveText::new(text)).expect("lend");
            assert_eq!(
                data(&state, "public.utf8-plain-text").as_deref(),
                Some(text.as_bytes())
            );
            assert!(data(&state, "public.png").is_none());
        }
        state.give_back();
        assert_eq!(
            data(&state, "public.png").as_deref(),
            Some(&b"\x89PNG\0picture"[..])
        );
        assert_eq!(
            data(&state, "public.html").as_deref(),
            Some(&b"<b>x</b>"[..])
        );
        assert_eq!(
            state.pasteboard.pasteboardItems().map(|items| items.len()),
            Some(2)
        );
        assert!(state.borrowed.is_none());
    }

    #[test]
    fn an_empty_clipboard_is_empty_again_after_a_paste() {
        let mut state = private();
        state.pasteboard.clearContents();
        state.lend(&SensitiveText::new("text")).expect("lend");
        state.give_back();
        assert!(data(&state, "public.utf8-plain-text").is_none());
    }

    #[test]
    fn a_newer_copy_wins_over_the_returned_content() {
        let mut state = private();
        copy_picture(&state);
        state.lend(&SensitiveText::new("text")).expect("lend");
        state.pasteboard.clearContents();
        let kind = unsafe { NSPasteboardTypeString };
        state
            .pasteboard
            .setString_forType(&NSString::from_str("newer"), kind);
        state.give_back();
        assert_eq!(
            data(&state, "public.utf8-plain-text").as_deref(),
            Some(&b"newer"[..])
        );
        assert!(data(&state, "public.png").is_none());
    }
}
