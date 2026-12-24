//! macOS `ScreenCaptureKit`, `AXUIElement`, and `CGEvent` driver.

mod activity;
mod capture;
mod clipboard;
mod input;
mod keyboard_layout;
mod launch;
pub(crate) mod main_thread;
pub(crate) mod provenance;
mod semantic;
mod stream;
mod window_state;

use std::sync::{Arc, Mutex};

use async_trait::async_trait;
use core_graphics::access::ScreenCaptureAccess;
use nexus_cua_protocol::{
    AccessibilityMode, ActionEffectStatus, ActionEvidenceKind, ActionKind,
    ApplicationLifecycleOperation, ApplicationProvenance, CaptureMode, ClipboardOperation,
    DeliveryMode, DeliveryPreference, DriverCapabilities, ElementState,
    ForegroundRestorationStatus, InputRoute, PROTOCOL_VERSION, PermissionState, PermissionStatus,
    Platform, PointerButton, SensitiveText, StatePredicate,
};
use nexus_cua_runtime::{
    DesktopDriver, DriverAction, DriverActionGuard, DriverActionOutput, DriverApplication,
    DriverClipboardSnapshot, DriverClipboardWriteOutput, DriverDisplay, DriverError,
    DriverErrorKind, DriverLaunchOutput, DriverLaunchableApplication, DriverObservation,
    DriverVerification, DriverWindow,
};
use objc2::MainThreadMarker;
use objc2_app_kit::{NSApplication, NSApplicationActivationPolicy};
use objc2_core_graphics::CGPreflightPostEventAccess;

use capture::{CaptureActor, NativeWindow};
use clipboard::{ClipboardActor, PASTE_READ_WINDOW};
use input::{InputAction, InputActor, KeyRoute};
use semantic::{SemanticAction, SemanticActor};
use tokio::sync::Semaphore;

use crate::observation::{contains_rect, fingerprint, fingerprints_match};

/// macOS native driver. Platform actors are initialized lazily on first use.
pub struct MacosDriver {
    activity: activity::ActivityActor,
    action_guard: Option<DriverActionGuard>,
    capture: CaptureActor,
    semantic: SemanticActor,
    input: InputActor,
    clipboard: ClipboardActor,
    provenance_workers: Arc<Semaphore>,
    provenance_cache: Arc<Mutex<provenance::Cache>>,
}

const PROVENANCE_WORKERS: usize = 2;

impl MacosDriver {
    /// Creates a driver without prompting for operating-system permissions.
    pub fn new() -> Result<Self, DriverError> {
        initialize_appkit()?;
        Ok(Self {
            activity: activity::ActivityActor::spawn()?,
            action_guard: None,
            capture: CaptureActor::spawn(),
            semantic: SemanticActor::spawn(),
            input: InputActor::spawn()?,
            clipboard: ClipboardActor::spawn()?,
            provenance_workers: Arc::new(Semaphore::new(PROVENANCE_WORKERS)),
            provenance_cache: Arc::new(Mutex::new(provenance::Cache::default())),
        })
    }

    async fn windows(&self) -> Result<Vec<NativeWindow>, DriverError> {
        if !ScreenCaptureAccess.preflight() {
            return Err(DriverError::new(
                DriverErrorKind::PermissionRequired,
                "macOS screen-recording permission is required for trusted-host discovery",
            )
            .retryable("grant_screen_recording_permission"));
        }
        self.capture.list_windows().await
    }

    async fn current_window(&self, key: &str) -> Result<NativeWindow, DriverError> {
        if !ScreenCaptureAccess.preflight() {
            return Err(DriverError::new(
                DriverErrorKind::PermissionRequired,
                "macOS screen-recording permission is required for target validation",
            )
            .retryable("grant_screen_recording_permission"));
        }
        self.capture.resolve_window(key.to_owned()).await
    }
}

impl MacosDriver {
    async fn observe_window_owned(
        &self,
        capture_session: Option<String>,
        window: &DriverWindow,
        include_screenshot: bool,
        accessibility: AccessibilityMode,
        application_scene: bool,
    ) -> Result<DriverObservation, DriverError> {
        if include_screenshot && !ScreenCaptureAccess.preflight() {
            return Err(DriverError::new(
                DriverErrorKind::PermissionRequired,
                "macOS screen-recording permission is required",
            )
            .retryable("grant_screen_recording_permission"));
        }
        let before = self.current_window(&window.key).await?;
        let (capture_key, capture_bounds) = if application_scene && include_screenshot {
            self.scene_target(&before).await?
        } else {
            (window.key.clone(), before.screen_bounds)
        };
        if include_screenshot {
            self.require_capturable_window(&before).await?;
        }
        let capture = async {
            if include_screenshot {
                self.capture
                    .capture_scoped(capture_session, capture_key.clone(), capture_bounds)
                    .await
                    .map(Some)
            } else {
                Ok(None)
            }
        };
        let semantics = async {
            if accessibility == AccessibilityMode::Disabled {
                Ok(None)
            } else {
                self.semantic
                    .snapshot(
                        before.pid,
                        before.window_number,
                        before.screen_bounds,
                        before.title.clone(),
                        accessibility,
                    )
                    .await
                    .map(Some)
            }
        };
        let (captured, semantics) = tokio::join!(capture, semantics);
        let background_recovery = |mut error: DriverError| {
            if !before.foreground && error.kind == DriverErrorKind::TargetUnavailable {
                error.recovery_action = Some("focus_window".to_owned());
            }
            error
        };
        // Capture may reject a suspended Stage Manager thumbnail before AX
        // reports its transformed geometry. Both reads need the same explicit
        // focus recovery; neither may activate the application implicitly.
        let captured = captured.map_err(background_recovery)?;
        let semantics = semantics.map_err(background_recovery)?;
        let after = self.current_window(&window.key).await?;
        if before.screen_bounds != after.screen_bounds {
            return Err(DriverError::new(
                DriverErrorKind::StaleObservation,
                "target geometry changed during observation",
            )
            .retryable("observe_window"));
        }
        let fingerprint = fingerprint(
            &capture_key,
            after.screen_bounds,
            captured.as_ref().map(|(image, _bounds)| image),
        );
        let (screenshot, screenshot_screen_bounds) = match captured {
            Some((image, bounds)) if bounds == capture_bounds => (Some(image), Some(bounds)),
            Some(_) => {
                return Err(DriverError::new(
                    DriverErrorKind::StaleObservation,
                    "captured surface does not match the target geometry",
                )
                .retryable("observe_window"));
            }
            None => (None, None),
        };
        let (elements, elements_complete, elements_truncation) = semantics.map_or_else(
            || (Vec::new(), true, None),
            |snapshot| (snapshot.elements, snapshot.complete, snapshot.truncation),
        );
        Ok(DriverObservation {
            window_key: window.key.clone(),
            window_screen_bounds: after.screen_bounds,
            screenshot,
            screenshot_screen_bounds,
            elements,
            elements_complete,
            elements_truncation,
            fingerprint: if application_scene && include_screenshot {
                format!("scene|{capture_key}|{capture_bounds:?}|{fingerprint}")
            } else {
                fingerprint
            },
        })
    }

    async fn require_capturable_window(&self, window: &NativeWindow) -> Result<(), DriverError> {
        let minimized = if macos_accessibility_client::accessibility::application_is_trusted() {
            self.semantic
                .window_minimized(
                    window.key.clone(),
                    window.pid,
                    window.window_number,
                    window.screen_bounds,
                    window.title.clone(),
                )
                .await
                .ok()
        } else {
            None
        };
        if minimized == Some(true) || (minimized.is_none() && !window.visible) {
            return Err(DriverError::new(
                DriverErrorKind::TargetUnavailable,
                "target is minimized or offscreen; restore the window or activate the application",
            )
            .retryable("restore_window"));
        }
        Ok(())
    }

    async fn scene_target(
        &self,
        window: &NativeWindow,
    ) -> Result<(String, nexus_cua_protocol::ScreenRect), DriverError> {
        let x = window.screen_bounds.x + window.screen_bounds.width / 2.0;
        let y = window.screen_bounds.y + window.screen_bounds.height / 2.0;
        let display = self
            .capture
            .list_displays()
            .await?
            .into_iter()
            .find(|display| {
                let bounds = display.screen_bounds;
                x >= bounds.x
                    && y >= bounds.y
                    && x < bounds.x + bounds.width
                    && y < bounds.y + bounds.height
            })
            .ok_or_else(|| {
                DriverError::new(
                    DriverErrorKind::TargetUnavailable,
                    "anchor window has no current display",
                )
            })?;
        let id = display.key.strip_prefix("sc-display:").ok_or_else(|| {
            DriverError::new(DriverErrorKind::Platform, "invalid native display identity")
        })?;
        Ok((format!("scene:{id}:{}", window.key), display.screen_bounds))
    }
}

fn initialize_appkit() -> Result<(), DriverError> {
    let main_thread = MainThreadMarker::new().ok_or_else(|| {
        DriverError::new(
            DriverErrorKind::Platform,
            "macOS driver must be created on the process main thread",
        )
    })?;
    let application = NSApplication::sharedApplication(main_thread);
    application.setActivationPolicy(NSApplicationActivationPolicy::Prohibited);
    Ok(())
}

#[async_trait]
impl DesktopDriver for MacosDriver {
    fn configure_max_image_edge(&self, edge: u32) -> Result<(), DriverError> {
        self.capture.configure_max_image_edge(edge)
    }

    fn session_started(
        &self,
        session_id: &nexus_cua_protocol::SessionId,
    ) -> Result<(), DriverError> {
        self.capture.session_started(session_id.as_str().to_owned())
    }

    fn session_closed(&self, session_id: &nexus_cua_protocol::SessionId) {
        self.capture.session_closed(session_id.as_str());
    }

    fn session_started_guarded(
        &self,
        session_id: &nexus_cua_protocol::SessionId,
        guard: DriverActionGuard,
        allow_foreground: bool,
    ) -> Result<(), DriverError> {
        self.session_started(session_id)?;
        if allow_foreground {
            self.activity.register(&guard)?;
        }
        Ok(())
    }

    async fn capabilities(&self) -> Result<DriverCapabilities, DriverError> {
        Ok(DriverCapabilities {
            observe_after: false,
            action_limits: nexus_cua_protocol::ActionLimits::default(),
            protocol_version: PROTOCOL_VERSION.to_owned(),
            runtime_version: env!("CARGO_PKG_VERSION").to_owned(),
            platform: Platform::Macos,
            primary_modifier: "command".to_owned(),
            capture_modes: vec![
                CaptureMode::Window,
                CaptureMode::Display,
                CaptureMode::ApplicationScene,
            ],
            accessibility_tree: true,
            input_routes: vec![
                InputRoute::Semantic,
                InputRoute::System,
                InputRoute::Background,
                InputRoute::Foreground,
            ],
            application_lifecycle: vec![ApplicationLifecycleOperation::Launch],
            clipboard: vec![
                ClipboardOperation::ReadText,
                ClipboardOperation::WriteText,
                ClipboardOperation::PasteText,
            ],
            actions: vec![
                ActionKind::FocusWindow,
                ActionKind::SetWindowBounds,
                ActionKind::SetWindowMinimized,
                ActionKind::TerminateApplication,
                ActionKind::FocusElement,
                ActionKind::InvokeElement,
                ActionKind::ClickPoint,
                ActionKind::PressPoint,
                ActionKind::SetValue,
                ActionKind::SetRangeValue,
                ActionKind::ToggleElement,
                ActionKind::SelectElement,
                ActionKind::SetExpanded,
                ActionKind::MovePointer,
                ActionKind::TypeText,
                ActionKind::PressKeys,
                ActionKind::Scroll,
                ActionKind::Drag,
            ],
        })
    }

    async fn permission_status(&self) -> Result<PermissionStatus, DriverError> {
        let accessibility = macos_accessibility_client::accessibility::application_is_trusted();
        Ok(PermissionStatus {
            screen_capture: if ScreenCaptureAccess.preflight() {
                PermissionState::Granted
            } else {
                PermissionState::Unknown
            },
            accessibility: if accessibility {
                PermissionState::Granted
            } else {
                PermissionState::Denied
            },
            input_control: if CGPreflightPostEventAccess()
                && objc2_core_graphics::CGPreflightListenEventAccess()
            {
                PermissionState::Granted
            } else {
                PermissionState::Denied
            },
        })
    }

    async fn list_applications(&self) -> Result<Vec<DriverApplication>, DriverError> {
        let mut applications = self.capture.list_applications().await?;
        let permit = Arc::clone(&self.provenance_workers)
            .try_acquire_owned()
            .map_err(|_| {
                DriverError::new(
                    DriverErrorKind::Busy,
                    "macOS provenance worker capacity is exhausted",
                )
                .retryable("retry_with_backoff")
            })?;
        let provenance_cache = Arc::clone(&self.provenance_cache);
        tokio::task::spawn_blocking(move || {
            let _permit = permit;
            let mut cache = provenance_cache.lock().map_err(|_| {
                DriverError::new(
                    DriverErrorKind::Platform,
                    "macOS provenance cache is unavailable",
                )
            })?;
            for application in &mut applications {
                if let ApplicationProvenance::Macos {
                    executable_path,
                    signing_team_id,
                    designated_requirement,
                    ..
                } = &mut application.provenance
                {
                    let signing = executable_path
                        .as_deref()
                        .map(|path| cache.inspect(&application.key, path))
                        .unwrap_or_default();
                    *signing_team_id = signing.team_id;
                    *designated_requirement = signing.designated_requirement;
                }
            }
            Ok(applications)
        })
        .await
        .map_err(|_| {
            DriverError::new(
                DriverErrorKind::Platform,
                "macOS provenance worker stopped unexpectedly",
            )
        })?
    }

    async fn list_launchable_applications(
        &self,
    ) -> Result<Vec<DriverLaunchableApplication>, DriverError> {
        let permit = Arc::clone(&self.provenance_workers)
            .try_acquire_owned()
            .map_err(|_| {
                DriverError::new(
                    DriverErrorKind::Busy,
                    "macOS launch discovery worker capacity is exhausted",
                )
                .retryable("retry_with_backoff")
            })?;
        let provenance_cache = Arc::clone(&self.provenance_cache);
        tokio::task::spawn_blocking(move || {
            let _permit = permit;
            let mut cache = provenance_cache.lock().map_err(|_| {
                DriverError::new(
                    DriverErrorKind::Platform,
                    "macOS provenance cache is unavailable",
                )
            })?;
            launch::discover(&mut cache)
        })
        .await
        .map_err(|_| {
            DriverError::new(
                DriverErrorKind::Platform,
                "macOS launch discovery worker stopped unexpectedly",
            )
        })?
    }

    async fn launch_application(
        &self,
        application: &DriverLaunchableApplication,
        allow_foreground_activation: bool,
    ) -> Result<DriverLaunchOutput, DriverError> {
        let window = self
            .capture
            .launch_application(
                application.launch_target.clone(),
                application.application_id.clone(),
                allow_foreground_activation,
            )
            .await?;
        let foreground = window.foreground;
        let permit = Arc::clone(&self.provenance_workers)
            .try_acquire_owned()
            .map_err(|_| {
                DriverError::new(
                    DriverErrorKind::Busy,
                    "macOS provenance worker capacity is exhausted after launch",
                )
                .retryable("discover_applications")
                .mutation_indeterminate()
            })?;
        let provenance_cache = Arc::clone(&self.provenance_cache);
        let launched = tokio::task::spawn_blocking(move || {
            let _permit = permit;
            let mut cache = provenance_cache.lock().map_err(|_| {
                DriverError::new(
                    DriverErrorKind::Platform,
                    "macOS provenance cache is unavailable after launch",
                )
                .mutation_indeterminate()
            })?;
            Ok(discovered_application(&window, &mut cache))
        })
        .await
        .map_err(|_| {
            DriverError::new(
                DriverErrorKind::Platform,
                "macOS provenance worker stopped after launch",
            )
            .mutation_indeterminate()
        })??;
        Ok(DriverLaunchOutput {
            application: launched,
            delivery_mode: if foreground {
                DeliveryMode::Foreground
            } else {
                DeliveryMode::System
            },
        })
    }

    async fn list_windows(
        &self,
        application_keys: &[String],
    ) -> Result<Vec<DriverWindow>, DriverError> {
        let windows: Vec<_> = self
            .windows()
            .await?
            .into_iter()
            .filter(|window| application_keys.contains(&window.application_key))
            .filter(|window| window.visible || !window.title.is_empty())
            .collect();
        let states = window_state::enhance(
            windows,
            macos_accessibility_client::accessibility::application_is_trusted(),
            |window: &NativeWindow| window.visible,
            |window: &NativeWindow| {
                self.semantic.window_minimized(
                    window.key.clone(),
                    window.pid,
                    window.window_number,
                    window.screen_bounds,
                    window.title.clone(),
                )
            },
        )
        .await;
        Ok(states
            .into_iter()
            .map(|(window, state)| {
                let mut projected = driver_window(window);
                projected.state = state;
                projected
            })
            .collect())
    }

    async fn list_displays(&self) -> Result<Vec<DriverDisplay>, DriverError> {
        if !ScreenCaptureAccess.preflight() {
            return Err(DriverError::new(
                DriverErrorKind::PermissionRequired,
                "macOS screen-recording permission is required for display discovery",
            )
            .retryable("grant_screen_recording_permission"));
        }
        Ok(self
            .capture
            .list_displays()
            .await?
            .into_iter()
            .map(|display| DriverDisplay {
                key: display.key,
                screen_bounds: display.screen_bounds,
                primary: display.primary,
            })
            .collect())
    }

    async fn observe_display(
        &self,
        display: &DriverDisplay,
    ) -> Result<(nexus_cua_runtime::RgbaImage, nexus_cua_protocol::ScreenRect), DriverError> {
        if !ScreenCaptureAccess.preflight() {
            return Err(DriverError::new(
                DriverErrorKind::PermissionRequired,
                "macOS screen-recording permission is required for display capture",
            )
            .retryable("grant_screen_recording_permission"));
        }
        self.capture
            .capture_display(display.key.clone(), display.screen_bounds)
            .await
    }

    async fn observe_window(
        &self,
        window: &DriverWindow,
        include_screenshot: bool,
        accessibility: AccessibilityMode,
    ) -> Result<DriverObservation, DriverError> {
        self.observe_window_owned(None, window, include_screenshot, accessibility, false)
            .await
    }

    async fn observe_window_scoped(
        &self,
        session_id: &nexus_cua_protocol::SessionId,
        window: &DriverWindow,
        include_screenshot: bool,
        accessibility: AccessibilityMode,
    ) -> Result<DriverObservation, DriverError> {
        self.observe_window_owned(
            Some(session_id.as_str().to_owned()),
            window,
            include_screenshot,
            accessibility,
            false,
        )
        .await
    }

    async fn observe_application_scene_scoped(
        &self,
        session_id: &nexus_cua_protocol::SessionId,
        window: &DriverWindow,
        include_screenshot: bool,
        accessibility: AccessibilityMode,
    ) -> Result<DriverObservation, DriverError> {
        self.observe_window_owned(
            Some(session_id.as_str().to_owned()),
            window,
            include_screenshot,
            accessibility,
            true,
        )
        .await
    }

    async fn read_clipboard(
        &self,
        max_text_bytes: usize,
    ) -> Result<DriverClipboardSnapshot, DriverError> {
        self.clipboard.read(max_text_bytes).await
    }

    async fn write_clipboard(
        &self,
        expected_change_marker: &str,
        text: &SensitiveText,
        max_text_bytes: usize,
    ) -> Result<DriverClipboardWriteOutput, DriverError> {
        self.clipboard
            .write(
                expected_change_marker.to_owned(),
                text.clone(),
                max_text_bytes,
            )
            .await
    }

    async fn observation_is_current(
        &self,
        window: &DriverWindow,
        fingerprint_value: &str,
    ) -> Result<bool, DriverError> {
        let current = self.current_window(&window.key).await?;
        if fingerprint_value.starts_with("scene|") {
            let (key, bounds) = self.scene_target(&current).await?;
            let (image, _) = self.capture.capture_signature(key.clone(), bounds).await?;
            let actual = format!(
                "scene|{key}|{bounds:?}|{}",
                fingerprint(&key, current.screen_bounds, Some(&image))
            );
            return Ok(fingerprints_match(fingerprint_value, &actual));
        }
        if fingerprint_value.contains(":visual:") {
            let (image, captured_bounds) = self
                .capture
                .capture_signature(window.key.clone(), current.screen_bounds)
                .await?;
            if captured_bounds != current.screen_bounds {
                return Ok(false);
            }
            let actual = fingerprint(&current.key, current.screen_bounds, Some(&image));
            let matches = fingerprints_match(fingerprint_value, &actual);
            if !matches {
                let geometry_changed = fingerprint_value.split_once(":visual:").map(|v| v.0)
                    != actual.split_once(":visual:").map(|v| v.0);
                return Err(DriverError::new(
                    DriverErrorKind::StaleObservation,
                    if geometry_changed {
                        "target window geometry changed since observation"
                    } else {
                        "target window content changed since observation"
                    },
                )
                .retryable("observe_window"));
            }
            Ok(matches)
        } else {
            Ok(fingerprint(&current.key, current.screen_bounds, None) == fingerprint_value)
        }
    }

    async fn settle_window(
        &self,
        window: &DriverWindow,
        application_scene: bool,
    ) -> Result<(), DriverError> {
        let current = self.current_window(&window.key).await?;
        let (key, bounds) = if application_scene {
            self.scene_target(&current).await?
        } else {
            (window.key.clone(), current.screen_bounds)
        };
        let mut previous = None;
        for attempt in 0..3 {
            if attempt > 0 {
                tokio::time::sleep(std::time::Duration::from_millis(50)).await;
            }
            let (image, _) = self.capture.capture_signature(key.clone(), bounds).await?;
            let signature = fingerprint(&key, bounds, Some(&image));
            if previous
                .as_ref()
                .is_some_and(|value: &String| fingerprints_match(value, &signature))
            {
                break;
            }
            previous = Some(signature);
        }
        Ok(())
    }

    async fn perform_action_scoped(
        &self,
        window: &DriverWindow,
        action: DriverAction,
        allow_foreground: bool,
        restore_foreground: bool,
        guard: DriverActionGuard,
    ) -> Result<DriverActionOutput, DriverError> {
        guard.check()?;
        let scoped = Self {
            activity: self.activity.clone(),
            capture: self.capture.guarded(guard.clone()),
            semantic: self.semantic.guarded(guard.clone()),
            input: self.input.guarded(guard.clone()),
            clipboard: self.clipboard.clone(),
            provenance_workers: Arc::clone(&self.provenance_workers),
            provenance_cache: Arc::clone(&self.provenance_cache),
            action_guard: Some(guard),
        };
        scoped
            .perform_action(window, action, allow_foreground, restore_foreground)
            .await
            .map_err(|error| {
                if scoped
                    .action_guard
                    .as_ref()
                    .is_some_and(DriverActionGuard::was_dispatched)
                {
                    error.mutation_indeterminate()
                } else {
                    error
                }
            })
    }

    async fn perform_action(
        &self,
        window: &DriverWindow,
        action: DriverAction,
        allow_foreground: bool,
        restore_foreground: bool,
    ) -> Result<DriverActionOutput, DriverError> {
        let foreground = matches!(
            &action,
            DriverAction::FocusWindow
                | DriverAction::ClickPoint {
                    delivery: DeliveryPreference::Foreground,
                    ..
                }
                | DriverAction::PressPoint { .. }
                | DriverAction::MovePointer { .. }
                | DriverAction::TypeText { .. }
                | DriverAction::PressKeys { .. }
                | DriverAction::Scroll { .. }
                | DriverAction::Drag { .. }
        );
        if foreground && !allow_foreground {
            return Err(DriverError::new(
                DriverErrorKind::ForegroundRequired,
                "action requires foreground input",
            )
            .mutation_not_dispatched());
        }
        if foreground && !CGPreflightPostEventAccess() {
            return Err(DriverError::new(
                DriverErrorKind::PermissionRequired,
                "macOS event-synthesis permission is required",
            )
            .mutation_not_dispatched());
        }
        if matches!(
            &action,
            DriverAction::ClickPoint { .. } | DriverAction::ClickScene { .. }
        ) && !CGPreflightPostEventAccess()
        {
            return Err(DriverError::new(
                DriverErrorKind::PermissionRequired,
                "macOS event-synthesis permission is required",
            )
            .mutation_not_dispatched());
        }
        let current = self
            .current_window(&window.key)
            .await
            .map_err(DriverError::mutation_not_dispatched)?;
        let restore = restore_foreground && action.supports_foreground_restoration();
        let previous = if restore {
            self.capture
                .foreground_owner()
                .await
                .map_err(DriverError::mutation_not_dispatched)?
        } else {
            None
        };
        let result = self.dispatch_action(&current, action).await;
        let restoration = if restore {
            match previous {
                Some(owner) => self
                    .capture
                    .restore_foreground_owner(owner, current.application_key.clone())
                    .await
                    .unwrap_or(ForegroundRestorationStatus::Failed),
                None => ForegroundRestorationStatus::TargetUnavailable,
            }
        } else {
            ForegroundRestorationStatus::NotRequested
        };
        result.map(|output| output.with_foreground_restoration(restoration))
    }

    async fn verify_state(
        &self,
        window: &DriverWindow,
        predicate: &StatePredicate,
    ) -> Result<DriverVerification, DriverError> {
        let current = self.current_window(&window.key).await?;
        let (matched, evidence) = match predicate {
            StatePredicate::WindowTitleContains { text } => (
                current.title.contains(text),
                "fresh window title comparison".to_owned(),
            ),
            StatePredicate::BoundsContained { inner, outer } => (
                contains_rect(*outer, *inner),
                "logical screen-bounds comparison".to_owned(),
            ),
            StatePredicate::ElementExists { role, name } => {
                let snapshot = self
                    .semantic
                    .snapshot(
                        current.pid,
                        current.window_number,
                        current.screen_bounds,
                        current.title.clone(),
                        AccessibilityMode::Interactive,
                    )
                    .await?;
                (
                    snapshot.elements.iter().any(|element| {
                        role.as_ref().is_none_or(|role| role == &element.role)
                            && name.as_ref().is_none_or(|name| name == &element.name)
                    }),
                    "fresh bounded accessibility snapshot".to_owned(),
                )
            }
            StatePredicate::ElementState {
                role,
                name,
                state,
                value,
            } => {
                let snapshot = self
                    .semantic
                    .snapshot(
                        current.pid,
                        current.window_number,
                        current.screen_bounds,
                        current.title.clone(),
                        AccessibilityMode::Interactive,
                    )
                    .await?;
                (
                    snapshot.elements.iter().any(|element| {
                        role.as_ref().is_none_or(|role| role == &element.role)
                            && name.as_ref().is_none_or(|name| name == &element.name)
                            && match state {
                                ElementState::Enabled => element.enabled == *value,
                                ElementState::Focused => element.focused == *value,
                                ElementState::Selected => element.selected == Some(*value),
                                ElementState::Checked => element.checked == Some(*value),
                                ElementState::Expanded => element.expanded == Some(*value),
                            }
                    }),
                    "fresh bounded accessibility state comparison".to_owned(),
                )
            }
        };
        Ok(DriverVerification { matched, evidence })
    }
}

impl MacosDriver {
    async fn focus_window(&self, current: &NativeWindow) -> Result<(), DriverError> {
        if !macos_accessibility_client::accessibility::application_is_trusted() {
            return Err(DriverError::new(
                DriverErrorKind::PermissionRequired,
                "window focus requires accessibility permission",
            )
            .mutation_not_dispatched());
        }
        main_thread::activate_application(
            current.pid,
            current.application_key.clone(),
            self.action_guard.clone(),
        )
        .await?;
        // Stage Manager reports transformed CG bounds while AX keeps the full
        // window geometry. Activate only on this explicit authorized action,
        // then wait for read-only identity convergence before raising once.
        let restored = tokio::time::timeout(std::time::Duration::from_millis(1000), async {
            for _ in 0..16 {
                let window = self.current_window(&current.key).await?;
                if self
                    .semantic
                    .window_minimized(
                        window.key.clone(),
                        window.pid,
                        window.window_number,
                        window.screen_bounds,
                        window.title.clone(),
                    )
                    .await
                    .is_ok()
                {
                    return Ok(window);
                }
                tokio::time::sleep(std::time::Duration::from_millis(50)).await;
            }
            Err(DriverError::new(
                DriverErrorKind::TargetUnresponsive,
                "window geometry did not converge after activation",
            ))
        })
        .await
        .map_err(|_| {
            DriverError::new(
                DriverErrorKind::TargetUnresponsive,
                "window activation did not settle before its deadline",
            )
            .mutation_indeterminate()
        })?
        .map_err(DriverError::mutation_indeterminate)?;
        self.semantic
            .raise_window(
                restored.pid,
                restored.window_number,
                restored.screen_bounds,
                restored.title,
            )
            .await
            .map_err(DriverError::mutation_indeterminate)
    }

    async fn dispatch_action(
        &self,
        current: &NativeWindow,
        action: DriverAction,
    ) -> Result<DriverActionOutput, DriverError> {
        let (delivery_mode, effect_status, evidence_kind) = match action {
            DriverAction::FocusWindow => {
                self.focus_window(current).await?;
                (
                    DeliveryMode::Foreground,
                    ActionEffectStatus::Unverified,
                    ActionEvidenceKind::DispatchAcceptance,
                )
            }
            DriverAction::SetWindowBounds { bounds } => {
                self.semantic
                    .set_window_bounds(
                        current.pid,
                        current.window_number,
                        current.screen_bounds,
                        current.title.clone(),
                        bounds,
                    )
                    .await?;
                (
                    DeliveryMode::System,
                    ActionEffectStatus::Confirmed,
                    ActionEvidenceKind::NativeReadback,
                )
            }
            DriverAction::SetWindowMinimized { minimized } => {
                self.semantic
                    .set_window_minimized(
                        current.pid,
                        current.window_number,
                        current.screen_bounds,
                        current.title.clone(),
                        minimized,
                    )
                    .await?;
                (
                    DeliveryMode::System,
                    ActionEffectStatus::Confirmed,
                    ActionEvidenceKind::NativeReadback,
                )
            }
            DriverAction::TerminateApplication => {
                self.capture
                    .terminate_application(current.application_key.clone())
                    .await?;
                (
                    DeliveryMode::System,
                    ActionEffectStatus::Confirmed,
                    ActionEvidenceKind::NativeReadback,
                )
            }
            background_click @ (DriverAction::ClickPoint {
                delivery: DeliveryPreference::Background,
                ..
            }
            | DriverAction::ClickScene { .. }) => {
                return self
                    .dispatch_background_click(current, background_click)
                    .await;
            }
            semantic_action @ (DriverAction::FocusElement { .. }
            | DriverAction::InvokeElement { .. }
            | DriverAction::SetValue { .. }
            | DriverAction::SetRangeValue { .. }
            | DriverAction::ToggleElement { .. }
            | DriverAction::SelectElement { .. }
            | DriverAction::SetExpanded { .. }) => {
                self.dispatch_semantic_action(semantic_action).await?;
                (
                    DeliveryMode::Semantic,
                    ActionEffectStatus::Unverified,
                    ActionEvidenceKind::DispatchAcceptance,
                )
            }
            input_action => {
                if matches!(
                    input_action,
                    DriverAction::TypeText { .. } | DriverAction::PressKeys { .. }
                ) {
                    self.focus_for_input(current).await?;
                }
                self.dispatch_input_action(current, input_action).await?;
                (
                    DeliveryMode::Foreground,
                    ActionEffectStatus::Unverified,
                    ActionEvidenceKind::DispatchAcceptance,
                )
            }
        };
        Ok(DriverActionOutput {
            delivery_mode,
            effect_status,
            evidence_kind,
            foreground_restoration: ForegroundRestorationStatus::NotRequested,
        })
    }

    async fn dispatch_semantic_action(&self, action: DriverAction) -> Result<(), DriverError> {
        let (element_key, action) = match action {
            DriverAction::FocusElement { element_key } => (element_key, SemanticAction::Focus),
            DriverAction::InvokeElement { element_key } => (element_key, SemanticAction::Invoke),
            DriverAction::SetValue { element_key, value } => {
                (element_key, SemanticAction::SetValue(value))
            }
            DriverAction::SetRangeValue { element_key, value } => {
                (element_key, SemanticAction::SetRangeValue(value))
            }
            DriverAction::ToggleElement { element_key } => (element_key, SemanticAction::Toggle),
            DriverAction::SelectElement { element_key } => (element_key, SemanticAction::Select),
            DriverAction::SetExpanded {
                element_key,
                expanded,
            } => (element_key, SemanticAction::SetExpanded(expanded)),
            _ => {
                return Err(DriverError::new(
                    DriverErrorKind::Unsupported,
                    "action is not a semantic operation",
                )
                .mutation_not_dispatched());
            }
        };
        self.semantic.perform(element_key, action).await
    }

    async fn dispatch_background_click(
        &self,
        current: &NativeWindow,
        action: DriverAction,
    ) -> Result<DriverActionOutput, DriverError> {
        let semantic_point = match &action {
            DriverAction::ClickPoint {
                point,
                button: PointerButton::Left,
                count: 1,
                delivery: DeliveryPreference::Background,
            } => Some(*point),
            _ => None,
        };
        if let Some(point) = semantic_point
            && self
                .semantic
                .invoke_at_point(
                    current.pid,
                    current.window_number,
                    current.screen_bounds,
                    current.title.clone(),
                    point,
                )
                .await?
        {
            return Ok(DriverActionOutput::unverified(DeliveryMode::Semantic));
        }
        self.dispatch_input_action(current, action).await?;
        Ok(DriverActionOutput::unverified(DeliveryMode::Background))
    }

    /// Only input that is sent straight to the application misses a system panel.
    async fn system_panel(
        &self,
        pid: i32,
        action: &DriverAction,
    ) -> Result<Option<u32>, DriverError> {
        match action {
            DriverAction::TypeText { .. }
            | DriverAction::PressKeys { .. }
            | DriverAction::ClickScene { .. }
            | DriverAction::ClickPoint {
                delivery: DeliveryPreference::Background,
                ..
            } => self.semantic.system_panel(pid).await,
            _ => Ok(None),
        }
    }

    async fn dispatch_input_action(
        &self,
        window: &NativeWindow,
        action: DriverAction,
    ) -> Result<(), DriverError> {
        let system_panel = self.system_panel(window.pid, &action).await?;
        let route = system_panel.map_or(KeyRoute::Application, |_| KeyRoute::Focus);
        let action = match action {
            DriverAction::ClickPoint {
                point,
                button,
                count,
                delivery: DeliveryPreference::Background,
            } => InputAction::ClickWindow {
                point,
                button,
                count,
                window: Some((window.window_number, window.screen_bounds)),
                system_panel,
            },
            DriverAction::ClickScene {
                point,
                button,
                count,
            } => InputAction::ClickWindow {
                point,
                button,
                count,
                window: None,
                system_panel,
            },
            DriverAction::ClickPoint {
                point,
                button,
                count,
                delivery: DeliveryPreference::Foreground,
            } => InputAction::Click {
                point,
                button,
                count,
            },
            DriverAction::PressPoint {
                point,
                button,
                duration_ms,
            } => InputAction::Press {
                point,
                button,
                duration_ms,
            },
            DriverAction::MovePointer { point, duration_ms } => {
                InputAction::Move { point, duration_ms }
            }
            DriverAction::TypeText { text, paste: true } => {
                self.clipboard.lend(text).await?;
                let result = self
                    .input
                    .perform(
                        window.pid,
                        InputAction::PressKeys(vec!["command".to_owned(), "v".to_owned()], route),
                    )
                    .await;
                self.clipboard.give_back_after(if result.is_ok() {
                    PASTE_READ_WINDOW
                } else {
                    std::time::Duration::ZERO
                });
                return result;
            }
            DriverAction::TypeText { text, paste: false } => InputAction::TypeText(text, route),
            DriverAction::PressKeys { keys } => InputAction::PressKeys(keys, route),
            DriverAction::Scroll {
                point,
                delta_x,
                delta_y,
                ..
            } => InputAction::Scroll {
                point,
                delta_x,
                delta_y,
            },
            DriverAction::Drag {
                from,
                to,
                duration_ms,
            } => InputAction::Drag {
                from,
                to,
                duration_ms,
            },
            _ => {
                return Err(DriverError::new(
                    DriverErrorKind::Unsupported,
                    "action is not a foreground input operation",
                )
                .mutation_not_dispatched());
            }
        };
        self.input.perform(window.pid, action).await
    }

    async fn focus_for_input(&self, window: &NativeWindow) -> Result<(), DriverError> {
        self.semantic
            .raise_window(
                window.pid,
                window.window_number,
                window.screen_bounds,
                window.title.clone(),
            )
            .await
            .map_err(DriverError::mutation_not_dispatched)
    }
}

fn driver_application(window: &NativeWindow) -> DriverApplication {
    DriverApplication {
        key: window.application_key.clone(),
        process_generation: window.application_key.clone(),
        identity: format!(
            "bundle:{}:executable:{}",
            window.bundle_id.as_deref().unwrap_or(""),
            window.executable_path.as_deref().unwrap_or("")
        ),
        name: window.application_name.clone(),
        application_id: window.application_id.clone(),
        foreground: window.foreground,
        provenance: ApplicationProvenance::Macos {
            bundle_id: window.bundle_id.clone(),
            executable_path: window.executable_path.clone(),
            signing_team_id: None,
            designated_requirement: None,
        },
    }
}

fn discovered_application(
    window: &NativeWindow,
    cache: &mut provenance::Cache,
) -> DriverApplication {
    let mut application = driver_application(window);
    let signing = window
        .executable_path
        .as_deref()
        .map(|path| cache.inspect(&window.application_key, path))
        .unwrap_or_default();
    application.provenance = ApplicationProvenance::Macos {
        bundle_id: window.bundle_id.clone(),
        executable_path: window.executable_path.clone(),
        signing_team_id: signing.team_id,
        designated_requirement: signing.designated_requirement,
    };
    application
}

fn driver_window(window: NativeWindow) -> DriverWindow {
    let application = driver_application(&window);
    DriverWindow {
        key: window.key,
        application,
        title: window.title,
        screen_bounds: window.screen_bounds,
        state: nexus_cua_protocol::WindowState::Normal,
        visible: window.visible,
        foreground: window.foreground,
    }
}
