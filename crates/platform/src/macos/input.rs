//! Serialized foreground input actor backed by `CGEvent`.

use std::sync::mpsc::{Receiver, SyncSender, TrySendError, sync_channel};
use std::thread;
use std::time::Duration;

use core_graphics::display::CGDisplay;
use core_graphics::event::{
    CGEvent, CGEventFlags, CGEventTapLocation, CGEventType, CGMouseButton, EventField, KeyCode,
    ScrollEventUnit,
};
use core_graphics::event_source::{CGEventSource, CGEventSourceStateID};
use core_graphics::geometry::CGPoint;
use foreign_types::ForeignType;
use nexus_cua_protocol::{PointerButton, ScreenPoint, ScreenRect, SensitiveText};
use nexus_cua_runtime::{DriverActionGuard, DriverError, DriverErrorKind};
use objc2::rc::{Retained, autoreleasepool};
use objc2_app_kit::{NSEvent, NSEventModifierFlags, NSEventType};
use objc2_foundation::{NSPoint, NSProcessInfo};
use tokio::sync::oneshot;
use zeroize::Zeroizing;

const COMMAND_CAPACITY: usize = 32;
const FRAME_INTERVAL: Duration = Duration::from_millis(16);
const POINTER_RETURN_DELAY: Duration = Duration::from_millis(40);
const MODIFIER_TAP_INTERVAL: Duration = Duration::from_millis(90);

unsafe extern "C" {
    fn CGEventSourceSetLocalEventsSuppressionInterval(source: *mut std::ffi::c_void, seconds: f64);
    fn CGEventSourceSetLocalEventsFilterDuringSuppressionState(
        source: *mut std::ffi::c_void,
        filter: u32,
        state: u32,
    );
}

fn permit_physical_input(source: &CGEventSource) {
    // Public CoreGraphics API: permit mouse | keyboard | system events in
    // both the post-event interval and synthetic drag suppression states.
    // The private source is live and owned by this serialized input actor.
    unsafe {
        CGEventSourceSetLocalEventsSuppressionInterval(source.as_ptr().cast(), 0.0);
        CGEventSourceSetLocalEventsFilterDuringSuppressionState(source.as_ptr().cast(), 7, 0);
        CGEventSourceSetLocalEventsFilterDuringSuppressionState(source.as_ptr().cast(), 7, 1);
    }
}

/// Where keyboard events enter the system.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(super) enum KeyRoute {
    /// Straight to the application, so a focus change cannot redirect them.
    Application,
    /// Like the real keyboard. A system open or save panel belongs to another
    /// process, and the application would keep keys sent to it for itself.
    Focus,
}

#[derive(Clone, Copy)]
struct Keys {
    pid: i32,
    route: KeyRoute,
}

impl Keys {
    fn target(self) -> Option<i32> {
        match self.route {
            KeyRoute::Application => Some(self.pid),
            KeyRoute::Focus => None,
        }
    }
}

#[derive(Clone)]
pub(super) struct InputActor {
    sender: SyncSender<InputCommand>,
    guard: Option<DriverActionGuard>,
}

pub(super) enum InputAction {
    Click {
        point: ScreenPoint,
        button: PointerButton,
        count: u8,
    },
    /// Reaches one window directly and leaves the system pointer alone.
    ClickWindow {
        point: ScreenPoint,
        button: PointerButton,
        count: u8,
        /// The exact window, or whichever of the application's is on top.
        window: Option<(u32, ScreenRect)>,
        /// An open system panel, which ignores clicks sent to the application.
        system_panel: Option<u32>,
    },
    Press {
        point: ScreenPoint,
        button: PointerButton,
        duration_ms: u32,
    },
    Move {
        point: ScreenPoint,
        duration_ms: u32,
    },
    TypeText(SensitiveText, KeyRoute),
    PressKeys(Vec<String>, KeyRoute),
    Scroll {
        point: ScreenPoint,
        delta_x: f64,
        delta_y: f64,
    },
    Drag {
        from: ScreenPoint,
        to: ScreenPoint,
        duration_ms: u32,
    },
}

impl InputActor {
    pub(super) fn spawn() -> Result<Self, DriverError> {
        let (sender, receiver) = sync_channel(COMMAND_CAPACITY);
        let (ready, ready_receiver) = sync_channel(1);
        thread::Builder::new()
            .name("nexus-cua-macos-input".to_owned())
            .spawn(move || match InputState::new() {
                Ok(state) => {
                    let _ = ready.send(Ok(()));
                    state.run(&receiver);
                }
                Err(error) => {
                    let _ = ready.send(Err(error));
                }
            })
            .map_err(|_| input_failure("failed to create macOS input actor"))?;
        ready_receiver
            .recv()
            .map_err(|_| input_failure("macOS input actor stopped during startup"))??;
        Ok(Self {
            sender,
            guard: None,
        })
    }

    pub(super) fn guarded(&self, guard: DriverActionGuard) -> Self {
        Self {
            sender: self.sender.clone(),
            guard: Some(guard),
        }
    }

    pub(super) async fn perform(&self, pid: i32, action: InputAction) -> Result<(), DriverError> {
        let (reply, receiver) = oneshot::channel();
        self.sender
            .try_send(InputCommand {
                pid,
                action,
                reply,
                guard: self.guard.clone(),
            })
            .map_err(|error| match error {
                TrySendError::Full(_) => {
                    DriverError::new(DriverErrorKind::Busy, "macOS input actor is busy")
                        .retryable("retry_with_backoff")
                        .mutation_not_dispatched()
                }
                TrySendError::Disconnected(_) => actor_stopped(()).mutation_not_dispatched(),
            })?;
        receiver.await.map_err(actor_stopped)?
    }
}

fn pointer_targets(action: &InputAction) -> [Option<ScreenPoint>; 2] {
    match action {
        InputAction::Click { point, .. }
        | InputAction::Press { point, .. }
        | InputAction::Scroll { point, .. } => [Some(*point), None],
        InputAction::Drag { from, to, .. } => [Some(*from), Some(*to)],
        _ => [None, None],
    }
}

struct InputCommand {
    guard: Option<DriverActionGuard>,
    pid: i32,
    action: InputAction,
    reply: oneshot::Sender<Result<(), DriverError>>,
}

struct InputState {
    guard: Option<DriverActionGuard>,
    source: CGEventSource,
}

impl InputState {
    fn new() -> Result<Self, DriverError> {
        let source = CGEventSource::new(CGEventSourceStateID::Private)
            .map_err(|()| input_failure("failed to create private CGEvent source"))?;
        permit_physical_input(&source);
        Ok(Self {
            source,
            guard: None,
        })
    }

    fn run(mut self, receiver: &Receiver<InputCommand>) {
        while let Ok(command) = receiver.recv() {
            self.guard = command.guard;
            let result = self.perform(command.pid, command.action);
            self.guard = None;
            let _ = command.reply.send(result);
        }
    }

    fn perform(&self, pid: i32, action: InputAction) -> Result<(), DriverError> {
        self.check_authority()?;
        for point in pointer_targets(&action).into_iter().flatten() {
            super::capture::owned_window_at(pid, point)?;
        }
        let resting = (self
            .guard
            .as_ref()
            .is_some_and(DriverActionGuard::returns_pointer)
            && matches!(
                action,
                InputAction::Click { .. } | InputAction::Scroll { .. } | InputAction::Drag { .. }
            ))
        .then(|| CGEvent::new(self.source.clone()).ok())
        .flatten()
        .map(|event| event.location());
        let result = self.dispatch(pid, action);
        if let Some(resting) = resting
            && result.is_ok()
        {
            // The application first has to see the pointer where it was used.
            thread::sleep(POINTER_RETURN_DELAY);
            if let Ok(back) =
                self.mouse_event(CGEventType::MouseMoved, resting, CGMouseButton::Left)
                && self.check_authority().is_ok()
            {
                Self::post_cleanup(&back, None);
            }
        }
        result
    }

    fn dispatch(&self, pid: i32, action: InputAction) -> Result<(), DriverError> {
        match action {
            InputAction::Click {
                point,
                button,
                count,
            } => self.click(point, button, count),
            InputAction::ClickWindow {
                point,
                button,
                count,
                window,
                system_panel,
            } => {
                let window = if let Some(window) = window {
                    window
                } else {
                    let window = super::capture::owned_window_at(pid, point)?;
                    if window.menu {
                        return Err(menu_needs_pointer());
                    }
                    (window.number, window.bounds)
                };
                if system_panel == Some(window.0) {
                    return Err(panel_needs_pointer());
                }
                self.click_window(pid, window, point, button, count)
            }
            InputAction::Press {
                point,
                button,
                duration_ms,
            } => self.press(point, button, duration_ms),
            InputAction::Move { point, duration_ms } => self.move_pointer(point, duration_ms),
            InputAction::TypeText(text, route) => {
                self.type_text(Keys { pid, route }, text.expose())
            }
            InputAction::PressKeys(keys, route) => self.press_keys(Keys { pid, route }, &keys),
            InputAction::Scroll {
                point,
                delta_x,
                delta_y,
            } => self.scroll(point, delta_x, delta_y),
            InputAction::Drag {
                from,
                to,
                duration_ms,
            } => self.drag(from, to, duration_ms),
        }
    }

    fn click(
        &self,
        point: ScreenPoint,
        button: PointerButton,
        count: u8,
    ) -> Result<(), DriverError> {
        let (down_type, up_type, native_button) = mouse_types(button);
        let point = cg_point(point);
        // Some menus ignore the first movement they see and select an item only
        // on the next one, so the pointer arrives in two steps.
        let beside = CGPoint::new(point.x - 1.0, point.y);
        let approach = self.mouse_event(CGEventType::MouseMoved, beside, native_button)?;
        let movement = self.mouse_event(CGEventType::MouseMoved, point, native_button)?;
        let mut events = Vec::with_capacity(usize::from(count));
        for click in 1..=count {
            let down = self.mouse_event(down_type, point, native_button)?;
            down.set_integer_value_field(EventField::MOUSE_EVENT_CLICK_STATE, i64::from(click));
            let up = self.mouse_event(up_type, point, native_button)?;
            up.set_integer_value_field(EventField::MOUSE_EVENT_CLICK_STATE, i64::from(click));
            events.push((down, up));
        }
        for step in [approach, movement] {
            self.post(&step, None)?;
            thread::sleep(FRAME_INTERVAL);
        }
        for (down, up) in events {
            self.post(&down, None)?;
            thread::sleep(Duration::from_millis(10));
            Self::post_cleanup(&up, None);
            thread::sleep(Duration::from_millis(10));
        }
        Ok(())
    }

    fn click_window(
        &self,
        pid: i32,
        (number, bounds): (u32, ScreenRect),
        point: ScreenPoint,
        button: PointerButton,
        count: u8,
    ) -> Result<(), DriverError> {
        let mut events = Vec::with_capacity(usize::from(count));
        for click in 1..=count {
            events.push((
                window_event(number, bounds, point, button, true, click)?,
                window_event(number, bounds, point, button, false, click)?,
            ));
        }
        for (down, up) in events {
            self.post(&down, Some(pid))?;
            thread::sleep(Duration::from_millis(10));
            Self::post_cleanup(&up, Some(pid));
            thread::sleep(Duration::from_millis(10));
        }
        Ok(())
    }

    fn press(
        &self,
        point: ScreenPoint,
        button: PointerButton,
        duration_ms: u32,
    ) -> Result<(), DriverError> {
        let (down_type, up_type, native_button) = mouse_types(button);
        let point = cg_point(point);
        // Construct both events before posting the down event so allocation
        // failure cannot leave a synthetic button held.
        let down = self.mouse_event(down_type, point, native_button)?;
        let up = self.mouse_event(up_type, point, native_button)?;
        self.post(&down, None)?;
        let result = self.wait_while_authorized(Duration::from_millis(u64::from(duration_ms)));
        if result.is_err()
            && let Ok(current) = CGEvent::new(self.source.clone())
        {
            up.set_location(current.location());
        }
        Self::post_cleanup(&up, None);
        result
    }

    fn move_pointer(&self, target: ScreenPoint, duration_ms: u32) -> Result<(), DriverError> {
        let current = CGEvent::new(self.source.clone())
            .map_err(|()| input_failure("failed to read current pointer location"))?
            .location();
        self.interpolate_mouse(
            current,
            cg_point(target),
            duration_ms,
            CGEventType::MouseMoved,
            CGMouseButton::Left,
        )
    }

    fn drag(
        &self,
        from: ScreenPoint,
        to: ScreenPoint,
        duration_ms: u32,
    ) -> Result<(), DriverError> {
        let from = cg_point(from);
        let to = cg_point(to);
        let movement = self.mouse_event(CGEventType::MouseMoved, from, CGMouseButton::Left)?;
        let down = self.mouse_event(CGEventType::LeftMouseDown, from, CGMouseButton::Left)?;
        let up = self.mouse_event(CGEventType::LeftMouseUp, from, CGMouseButton::Left)?;
        self.post(&movement, None)?;
        self.post(&down, None)?;
        let result = self.interpolate_mouse(
            from,
            to,
            duration_ms,
            CGEventType::LeftMouseDragged,
            CGMouseButton::Left,
        );
        let release_at = if result.is_ok() {
            to
        } else {
            CGEvent::new(self.source.clone()).map_or(from, |event| event.location())
        };
        up.set_location(release_at);
        Self::post_cleanup(&up, None);
        result
    }

    fn interpolate_mouse(
        &self,
        from: CGPoint,
        to: CGPoint,
        duration_ms: u32,
        event_type: CGEventType,
        button: CGMouseButton,
    ) -> Result<(), DriverError> {
        let steps = (duration_ms / 16).clamp(1, 625);
        for step in 1..=steps {
            let progress = f64::from(step) / f64::from(steps);
            let point = CGPoint::new(
                from.x + (to.x - from.x) * progress,
                from.y + (to.y - from.y) * progress,
            );
            self.post(&self.mouse_event(event_type, point, button)?, None)?;
            if step < steps {
                thread::sleep(FRAME_INTERVAL);
            }
        }
        Ok(())
    }

    fn type_text(&self, target: Keys, text: &str) -> Result<(), DriverError> {
        let utf16 = Zeroizing::new(text.encode_utf16().collect::<Vec<_>>());
        for chunk in crate::input_text::chunks(&utf16) {
            let down = CGEvent::new_keyboard_event(self.source.clone(), 0, true)
                .map_err(|()| input_failure("failed to create Unicode key-down event"))?;
            down.set_string_from_utf16_unchecked(chunk);
            let up = CGEvent::new_keyboard_event(self.source.clone(), 0, false)
                .map_err(|()| input_failure("failed to create Unicode key-up event"))?;
            up.set_string_from_utf16_unchecked(chunk);
            // The driver confirms this application is active before dispatch.
            // PID routing prevents a concurrent focus change from leaking
            // keyboard content into an unrelated foreground application.
            self.post_key(&down, target)?;
            Self::post_cleanup(&up, target.target());
            thread::sleep(Duration::from_millis(5));
        }
        Ok(())
    }

    fn press_keys(&self, target: Keys, keys: &[String]) -> Result<(), DriverError> {
        if keys.len() == 1 && keys[0].len() == 1 && keys[0].is_ascii() {
            return self.type_text(target, &keys[0]);
        }
        let mut flags = CGEventFlags::empty();
        let mut modifiers = Vec::new();
        let mut primary = Vec::new();
        for key in keys {
            let modifier = match nexus_cua_protocol::canonical_key(key) {
                "mod" | "meta" | "command" => {
                    Some((KeyCode::COMMAND, CGEventFlags::CGEventFlagCommand))
                }
                "control" => Some((KeyCode::CONTROL, CGEventFlags::CGEventFlagControl)),
                "alt" | "option" => Some((KeyCode::OPTION, CGEventFlags::CGEventFlagAlternate)),
                "shift" => Some((KeyCode::SHIFT, CGEventFlags::CGEventFlagShift)),
                _ => None,
            };
            if let Some((keycode, flag)) = modifier {
                flags |= flag;
                if !modifiers.iter().any(|(candidate, _)| *candidate == keycode) {
                    modifiers.push((keycode, flag));
                }
            } else if key.len() == 1 && key.is_ascii() {
                let (code, shift) =
                    super::keyboard_layout::character_key(u16::from(key.as_bytes()[0]))
                        .ok_or_else(|| unsupported_key(key))?;
                if shift {
                    flags |= CGEventFlags::CGEventFlagShift;
                }
                primary.push(code);
            } else {
                primary.push(
                    key_code(nexus_cua_protocol::canonical_key(key))
                        .ok_or_else(|| unsupported_key(key))?,
                );
            }
        }
        if primary.is_empty() {
            let [(keycode, flag)] = modifiers[..] else {
                return Err(unsupported_key("several modifiers without a key"));
            };
            return self.tap_modifier(target, keycode, flag, keys.len());
        }

        let mut events = Vec::with_capacity(modifiers.len() * 2 + primary.len() * 2);
        let mut active_flags = CGEventFlags::empty();
        for (keycode, flag) in &modifiers {
            active_flags |= *flag;
            events.push((
                self.keyboard_event(*keycode, true, active_flags)?,
                *keycode,
                true,
            ));
        }
        for keycode in primary {
            events.push((self.keyboard_event(keycode, true, flags)?, keycode, true));
            events.push((self.keyboard_event(keycode, false, flags)?, keycode, false));
        }
        for (keycode, flag) in modifiers.into_iter().rev() {
            active_flags.remove(flag);
            events.push((
                self.keyboard_event(keycode, false, active_flags)?,
                keycode,
                false,
            ));
        }
        self.dispatch_chord(target, &events)
    }

    /// Taps one modifier alone, such as the double Shift that opens a search.
    fn tap_modifier(
        &self,
        target: Keys,
        keycode: u16,
        flag: CGEventFlags,
        taps: usize,
    ) -> Result<(), DriverError> {
        let events = [
            (self.keyboard_event(keycode, true, flag)?, keycode, true),
            (
                self.keyboard_event(keycode, false, CGEventFlags::empty())?,
                keycode,
                false,
            ),
        ];
        for tap in 0..taps {
            if tap > 0 {
                thread::sleep(MODIFIER_TAP_INTERVAL);
            }
            self.dispatch_chord(target, &events)?;
        }
        Ok(())
    }

    fn dispatch_chord(
        &self,
        target: Keys,
        events: &[(CGEvent, u16, bool)],
    ) -> Result<(), DriverError> {
        let mut held = std::collections::BTreeSet::new();
        let mut interrupted = None;
        for (event, key, down) in events {
            // Modifier events may be FlagsChanged for both press and release.
            if *down {
                if interrupted.is_none() {
                    match self.post_key(event, target) {
                        Ok(()) => {
                            held.insert(*key);
                        }
                        Err(error) => interrupted = Some(error),
                    }
                }
            } else if held.remove(key) {
                Self::post_cleanup(event, target.target());
            }
        }
        interrupted.map_or_else(|| self.check_authority(), Err)
    }

    fn keyboard_event(
        &self,
        keycode: u16,
        key_down: bool,
        flags: CGEventFlags,
    ) -> Result<CGEvent, DriverError> {
        let event = CGEvent::new_keyboard_event(self.source.clone(), keycode, key_down)
            .map_err(|()| input_failure("failed to create keyboard event"))?;
        event.set_flags(flags);
        Ok(event)
    }

    fn scroll(&self, point: ScreenPoint, delta_x: f64, delta_y: f64) -> Result<(), DriverError> {
        let event = CGEvent::new_scroll_event(
            self.source.clone(),
            ScrollEventUnit::PIXEL,
            2,
            bounded_i32(-delta_y),
            bounded_i32(-delta_x),
            0,
        )
        .map_err(|()| input_failure("failed to create scroll event"))?;
        event.set_location(cg_point(point));
        self.post(
            &self.mouse_event(
                CGEventType::MouseMoved,
                cg_point(point),
                CGMouseButton::Left,
            )?,
            None,
        )?;
        thread::sleep(FRAME_INTERVAL);
        self.post(&event, None)?;
        Ok(())
    }

    fn check_authority(&self) -> Result<(), DriverError> {
        self.guard.as_ref().map_or(Ok(()), DriverActionGuard::check)
    }

    fn post(&self, event: &CGEvent, pid: Option<i32>) -> Result<(), DriverError> {
        if let Some(guard) = &self.guard {
            guard.begin_dispatch()?;
        }
        Self::post_cleanup(event, pid);
        Ok(())
    }

    /// Focus routing follows the system focus, so it stops as soon as another
    /// application comes to the front.
    fn post_key(&self, event: &CGEvent, target: Keys) -> Result<(), DriverError> {
        if target.route == KeyRoute::Focus && super::capture::foreground_pid() != Some(target.pid) {
            return Err(DriverError::new(
                DriverErrorKind::ForegroundRequired,
                "another application took the keyboard focus from the system panel",
            )
            .retryable("focus_window"));
        }
        self.post(event, target.target())
    }

    fn post_cleanup(event: &CGEvent, pid: Option<i32>) {
        super::activity::mark(event);
        match pid {
            Some(pid) => event.post_to_pid(pid),
            None => event.post(CGEventTapLocation::HID),
        }
    }

    fn wait_while_authorized(&self, duration: Duration) -> Result<(), DriverError> {
        let deadline = std::time::Instant::now() + duration;
        while std::time::Instant::now() < deadline {
            self.check_authority()?;
            thread::sleep(
                deadline
                    .saturating_duration_since(std::time::Instant::now())
                    .min(FRAME_INTERVAL),
            );
        }
        self.check_authority()
    }

    fn mouse_event(
        &self,
        event_type: CGEventType,
        point: CGPoint,
        button: CGMouseButton,
    ) -> Result<CGEvent, DriverError> {
        CGEvent::new_mouse_event(self.source.clone(), event_type, point, button)
            .map_err(|()| input_failure("failed to create pointer event"))
    }
}

fn menu_needs_pointer() -> DriverError {
    DriverError::new(
        DriverErrorKind::Unsupported,
        "an open menu only takes clicks from the system pointer",
    )
    .mutation_not_dispatched()
}

fn panel_needs_pointer() -> DriverError {
    DriverError::new(
        DriverErrorKind::Unsupported,
        "a system open or save panel only takes clicks from the system pointer",
    )
    .mutation_not_dispatched()
}

/// Builds a mouse event that already names its window. The system adds the
/// window only to events that travel with the pointer; `AppKit` drops an event
/// posted to a process without one.
fn window_event(
    number: u32,
    bounds: ScreenRect,
    point: ScreenPoint,
    button: PointerButton,
    down: bool,
    click: u8,
) -> Result<CGEvent, DriverError> {
    let kind = match (button, down) {
        (PointerButton::Left, true) => NSEventType::LeftMouseDown,
        (PointerButton::Left, false) => NSEventType::LeftMouseUp,
        (PointerButton::Middle, true) => NSEventType::OtherMouseDown,
        (PointerButton::Middle, false) => NSEventType::OtherMouseUp,
        (PointerButton::Right, true) => NSEventType::RightMouseDown,
        (PointerButton::Right, false) => NSEventType::RightMouseUp,
    };
    let height = CGDisplay::main().bounds().size.height;
    // AppKit cannot look up another application's window, so it flips the
    // location against the main display. Undoing that leaves the offset from
    // the window's top-left corner, which the receiver reads.
    let location = NSPoint::new(point.x - bounds.x, height - (point.y - bounds.y));
    autoreleasepool(|_| {
        let event = NSEvent::mouseEventWithType_location_modifierFlags_timestamp_windowNumber_context_eventNumber_clickCount_pressure(
            kind,
            location,
            NSEventModifierFlags::empty(),
            NSProcessInfo::processInfo().systemUptime(),
            isize::try_from(number).map_err(|_| input_failure("window number is out of range"))?,
            None,
            0,
            isize::from(click),
            if down { 1.0 } else { 0.0 },
        )
        .and_then(|event| event.CGEvent())
        .ok_or_else(|| input_failure("failed to create window pointer event"))?;
        // SAFETY: Both crates wrap the same CoreFoundation object, and the
        // owned reference moves from one wrapper to the other.
        let event = unsafe { CGEvent::from_ptr(Retained::into_raw(event).cast()) };
        // AppKit leaves this at the left button for every event type, and Java
        // applications read it instead of the type.
        event.set_integer_value_field(
            EventField::MOUSE_EVENT_BUTTON_NUMBER,
            match button {
                PointerButton::Left => 0,
                PointerButton::Right => 1,
                PointerButton::Middle => 2,
            },
        );
        for field in [
            EventField::MOUSE_EVENT_WINDOW_UNDER_MOUSE_POINTER,
            EventField::MOUSE_EVENT_WINDOW_UNDER_MOUSE_POINTER_THAT_CAN_HANDLE_THIS_EVENT,
        ] {
            event.set_integer_value_field(field, i64::from(number));
        }
        Ok(event)
    })
}

fn cg_point(point: ScreenPoint) -> CGPoint {
    CGPoint::new(point.x, point.y)
}

fn mouse_types(button: PointerButton) -> (CGEventType, CGEventType, CGMouseButton) {
    match button {
        PointerButton::Left => (
            CGEventType::LeftMouseDown,
            CGEventType::LeftMouseUp,
            CGMouseButton::Left,
        ),
        PointerButton::Middle => (
            CGEventType::OtherMouseDown,
            CGEventType::OtherMouseUp,
            CGMouseButton::Center,
        ),
        PointerButton::Right => (
            CGEventType::RightMouseDown,
            CGEventType::RightMouseUp,
            CGMouseButton::Right,
        ),
    }
}

fn key_code(key: &str) -> Option<u16> {
    Some(match key {
        "enter" | "return" => KeyCode::RETURN,
        "tab" => KeyCode::TAB,
        "space" => KeyCode::SPACE,
        "backspace" => KeyCode::DELETE,
        "delete" => KeyCode::FORWARD_DELETE,
        "escape" => KeyCode::ESCAPE,
        "left" => KeyCode::LEFT_ARROW,
        "right" => KeyCode::RIGHT_ARROW,
        "up" => KeyCode::UP_ARROW,
        "down" => KeyCode::DOWN_ARROW,
        "home" => KeyCode::HOME,
        "end" => KeyCode::END,
        "page_up" => KeyCode::PAGE_UP,
        "page_down" => KeyCode::PAGE_DOWN,
        "f1" => KeyCode::F1,
        "f2" => KeyCode::F2,
        "f3" => KeyCode::F3,
        "f4" => KeyCode::F4,
        "f5" => KeyCode::F5,
        "f6" => KeyCode::F6,
        "f7" => KeyCode::F7,
        "f8" => KeyCode::F8,
        "f9" => KeyCode::F9,
        "f10" => KeyCode::F10,
        "f11" => KeyCode::F11,
        "f12" => KeyCode::F12,
        _ => return None,
    })
}

// The clamp proves that the rounded native scroll delta fits in i32.
#[allow(clippy::cast_possible_truncation)]
fn bounded_i32(value: f64) -> i32 {
    value
        .round()
        .clamp(f64::from(i32::MIN), f64::from(i32::MAX)) as i32
}

fn unsupported_key(key: &str) -> DriverError {
    DriverError::new(
        DriverErrorKind::Unsupported,
        format!("unsupported normalized key: {key}"),
    )
    // Keys are resolved before the first event is posted.
    .mutation_not_dispatched()
}

fn input_failure(message: &str) -> DriverError {
    DriverError::new(DriverErrorKind::Platform, message)
}

fn actor_stopped<T>(_error: T) -> DriverError {
    DriverError::new(DriverErrorKind::Platform, "macOS input actor stopped")
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn private_source_keeps_physical_input_enabled_during_holds() {
        unsafe extern "C" {
            fn CGEventSourceGetLocalEventsSuppressionInterval(source: *mut std::ffi::c_void)
            -> f64;
            fn CGEventSourceGetLocalEventsFilterDuringSuppressionState(
                source: *mut std::ffi::c_void,
                state: u32,
            ) -> u32;
        }
        let state = InputState::new().expect("create private source");
        let source = state.source.as_ptr().cast();
        // Read back the native source's effective policy, without posting events.
        unsafe {
            assert!(CGEventSourceGetLocalEventsSuppressionInterval(source).abs() < f64::EPSILON);
            assert_eq!(
                CGEventSourceGetLocalEventsFilterDuringSuppressionState(source, 0),
                7
            );
            assert_eq!(
                CGEventSourceGetLocalEventsFilterDuringSuppressionState(source, 1),
                7
            );
        }
    }

    #[test]
    fn window_events_name_their_window_and_count_from_its_corner() {
        const WINDOW_NUMBER: u32 = 51;
        let bounds = ScreenRect {
            x: -500.0,
            y: 300.0,
            width: 400.0,
            height: 200.0,
        };
        let point = ScreenPoint {
            x: -420.0,
            y: 330.0,
        };
        for (button, number, down) in [
            (PointerButton::Left, 0, true),
            (PointerButton::Right, 1, true),
            (PointerButton::Right, 1, false),
            (PointerButton::Middle, 2, true),
        ] {
            let event = window_event(987_654, bounds, point, button, down, 2).unwrap();
            assert_eq!(event.get_integer_value_field(WINDOW_NUMBER), 987_654);
            assert_eq!(
                event.get_integer_value_field(EventField::MOUSE_EVENT_BUTTON_NUMBER),
                number
            );
            assert_eq!(
                event.get_integer_value_field(EventField::MOUSE_EVENT_CLICK_STATE),
                2
            );
            let at = event.location();
            assert!((at.x - 80.0).abs() < 0.01 && (at.y - 30.0).abs() < 0.01);
        }
    }

    #[test]
    fn delete_and_backspace_have_opposite_directions() {
        assert_eq!(key_code("backspace"), Some(KeyCode::DELETE));
        assert_eq!(key_code("delete"), Some(KeyCode::FORWARD_DELETE));
        assert_ne!(key_code("delete"), key_code("backspace"));
    }
}
