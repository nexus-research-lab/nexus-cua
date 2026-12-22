//! Authenticated command dispatch with in-process idempotency.

use std::collections::HashMap;
use std::sync::Arc;
use std::time::Duration;

use nexus_cua_protocol::{
    AuthorizationToken, Command, CommandResult, CuaError, ErrorCode, MutationAdmission,
    MutationDisposition, MutationReconciliation, MutationStatus, PROTOCOL_VERSION, RequestEnvelope,
    RequestId, ResponseEnvelope, ResponseOutcome, SessionId,
};
use nexus_cua_runtime::Runtime;
use sha2::{Digest, Sha256};
use tokio::sync::{Mutex, watch};
use tokio::time::Instant;
use tracing::{debug, info, warn};
use zeroize::Zeroizing;

use crate::TransportError;
use crate::auth::TokenVerifier;

const MAX_REQUEST_ID_BYTES: usize = 128;

/// Authenticates, deduplicates, and executes protocol requests.
pub struct Dispatcher {
    runtime: Arc<Runtime>,
    token: TokenVerifier,
    ledger: Arc<Mutex<RequestLedger>>,
    max_request_timeout_ms: u32,
    runtime_epoch: String,
}

impl Dispatcher {
    /// Creates a dispatcher. Tokens outside the supported bounded length are rejected.
    ///
    /// # Errors
    ///
    /// Returns an error when an authority or resource bound is invalid.
    pub fn new(
        runtime: Arc<Runtime>,
        token: &AuthorizationToken,
        max_inflight_requests: usize,
        max_completed_requests: usize,
        completed_request_ttl: Duration,
        max_request_timeout_ms: u32,
    ) -> Result<Self, TransportError> {
        if max_inflight_requests == 0
            || max_completed_requests == 0
            || completed_request_ttl.is_zero()
            || max_request_timeout_ms == 0
        {
            return Err(TransportError::InvalidConfiguration(
                "request ledger and timeout bounds must be non-zero".to_owned(),
            ));
        }
        let token = TokenVerifier::new(token).ok_or_else(|| {
            TransportError::InvalidConfiguration(
                "authorization token must contain at least 32 bytes".to_owned(),
            )
        })?;
        let runtime_epoch = runtime.epoch().to_owned();
        Ok(Self {
            runtime,
            token,
            ledger: Arc::new(Mutex::new(RequestLedger {
                entries: HashMap::new(),
                inflight_requests: 0,
                max_inflight_requests,
                max_completed_requests,
                completed_request_ttl,
            })),
            max_request_timeout_ms,
            runtime_epoch,
        })
    }

    /// Dispatches one decoded request without logging secret command content.
    pub async fn dispatch(&self, request: RequestEnvelope) -> ResponseEnvelope {
        let started = Instant::now();
        let operation = operation_name(&request.command);
        let request_id_log = request_id_log_value(&request.request_id).to_owned();
        let response = self.dispatch_inner(request, operation).await;
        let (status, error_code) = response_status(&response);
        info!(
            request_id = request_id_log,
            operation,
            status,
            error_code,
            wait_elapsed_us = elapsed_micros(started),
            "local request completed"
        );
        response
    }

    async fn dispatch_inner(
        &self,
        request: RequestEnvelope,
        operation: &'static str,
    ) -> ResponseEnvelope {
        let request_id = request.request_id.clone();
        let is_mutation = is_mutation_command(&request.command);
        let digest = match self.validate_request(&request) {
            Ok(digest) => digest,
            Err(error) => {
                return pre_admission_failure(request_id, error, is_mutation);
            }
        };
        if let Command::ReconcileMutation(input) = &request.command {
            if !valid_request_id(&input.request_id) || input.wait_ms > self.max_request_timeout_ms {
                return failure(
                    request_id,
                    public_error(
                        ErrorCode::InvalidRequest,
                        "reconciliation request_id or wait_ms is outside the configured bound",
                        false,
                        Some("fix_reconciliation_request"),
                    ),
                );
            }
            let result = match self
                .reconcile_mutation(
                    &input.request_id,
                    Duration::from_millis(u64::from(input.wait_ms)),
                )
                .await
            {
                Ok(result) => result,
                Err(error) => return failure(request_id, error),
            };
            return ResponseEnvelope {
                protocol_version: PROTOCOL_VERSION.to_owned(),
                request_id,
                outcome: ResponseOutcome::Success {
                    result: CommandResult::MutationReconciled(result),
                },
            };
        }
        let deadline =
            Instant::now() + std::time::Duration::from_millis(u64::from(request.timeout_ms));
        // Never hold the request ledger while waiting on the session registry.
        // This hint cannot grant authority or skip normal deduplication.
        let closing = match &request.command {
            Command::CloseSession(input)
                if self.runtime.is_session_active(&input.session_id).await =>
            {
                Some(&input.session_id)
            }
            _ => None,
        };
        let begin = self
            .begin_request(&request_id, digest, is_mutation, closing)
            .await;
        self.resolve_request(begin, request, digest, operation, deadline, is_mutation)
            .await
    }

    fn validate_request(&self, request: &RequestEnvelope) -> Result<[u8; 32], CuaError> {
        if request.protocol_version != PROTOCOL_VERSION {
            return Err(public_error(
                ErrorCode::ProtocolMismatch,
                "unsupported protocol version",
                false,
                Some("negotiate_protocol_version"),
            ));
        }
        if !self.token.accepts(&request.authorization) {
            warn!(
                request_id = request_id_log_value(&request.request_id),
                "rejected unauthorized local request"
            );
            return Err(public_error(
                ErrorCode::Unauthorized,
                "invalid local transport authorization",
                false,
                None,
            ));
        }
        if !valid_request_id(&request.request_id) {
            return Err(public_error(
                ErrorCode::InvalidRequest,
                "request_id is empty, too long, or not normalized",
                false,
                Some("use_fresh_request_id"),
            ));
        }
        if request.timeout_ms == 0 || request.timeout_ms > self.max_request_timeout_ms {
            return Err(public_error(
                ErrorCode::InvalidRequest,
                "timeout_ms is outside the configured bound",
                false,
                Some("use_bounded_timeout"),
            ));
        }
        command_digest(&request.command).ok_or_else(|| {
            public_error(
                ErrorCode::Internal,
                "failed to compute request identity",
                false,
                None,
            )
        })
    }

    async fn resolve_request(
        &self,
        begin: BeginRequest,
        request: RequestEnvelope,
        digest: [u8; 32],
        operation: &'static str,
        deadline: Instant,
        is_mutation: bool,
    ) -> ResponseEnvelope {
        let request_id = request.request_id;
        match begin {
            BeginRequest::Execute(receiver) => {
                debug!(request_id = %request_id, operation, "dispatching local request");
                self.spawn_execution(request_id.clone(), digest, operation, request.command);
                wait_for_response(receiver, deadline)
                    .await
                    .unwrap_or_else(|| deadline_exceeded(request_id, is_mutation))
            }
            BeginRequest::Replay(response) => {
                debug!(request_id = %request_id, operation, "replayed idempotent response");
                *response
            }
            BeginRequest::Wait(receiver) => wait_for_response(receiver, deadline)
                .await
                .unwrap_or_else(|| deadline_exceeded(request_id, is_mutation)),
            BeginRequest::Busy => pre_admission_failure(
                request_id,
                public_error(
                    ErrorCode::Busy,
                    "in-flight request capacity is exhausted",
                    true,
                    Some("retry_after_capacity"),
                ),
                is_mutation,
            ),
            BeginRequest::Conflict => pre_admission_failure(
                request_id,
                public_error(
                    ErrorCode::InvalidRequest,
                    "request_id was already used for a different command",
                    false,
                    Some("use_fresh_request_id"),
                ),
                is_mutation,
            ),
        }
    }

    async fn begin_request(
        &self,
        request_id: &RequestId,
        digest: [u8; 32],
        is_mutation: bool,
        closing: Option<&SessionId>,
    ) -> BeginRequest {
        let mut ledger = self.ledger.lock().await;
        ledger.purge_expired(Instant::now());
        match ledger.entries.get(request_id) {
            Some(RequestEntry::Pending {
                digest: existing,
                response,
                ..
            }) if *existing == digest => BeginRequest::Wait(response.subscribe()),
            Some(RequestEntry::Complete {
                digest: existing,
                response,
                ..
            }) if *existing == digest => BeginRequest::Replay(response.clone()),
            Some(_) => BeginRequest::Conflict,
            None if !ledger.has_capacity(closing, self.runtime.session_limit()) => {
                BeginRequest::Busy
            }
            None => {
                let (response, receiver) = watch::channel(None);
                ledger.entries.insert(
                    request_id.clone(),
                    RequestEntry::Pending {
                        digest,
                        closing: closing.cloned(),
                        is_mutation,
                        response,
                    },
                );
                ledger.inflight_requests += 1;
                BeginRequest::Execute(receiver)
            }
        }
    }

    fn spawn_execution(
        &self,
        request_id: RequestId,
        digest: [u8; 32],
        operation: &'static str,
        command: Command,
    ) {
        let runtime = Arc::clone(&self.runtime);
        let ledger = Arc::clone(&self.ledger);
        let is_mutation = is_mutation_command(&command);
        tokio::spawn(async move {
            let started = Instant::now();
            let outcome = match runtime.execute(command).await {
                Ok(result) => ResponseOutcome::Success { result },
                Err(error) => ResponseOutcome::Error { error },
            };
            let response = ResponseEnvelope {
                protocol_version: PROTOCOL_VERSION.to_owned(),
                request_id: request_id.clone(),
                outcome,
            };
            let (status, error_code) = response_status(&response);
            complete_request(&ledger, request_id.clone(), digest, is_mutation, response).await;
            info!(
                request_id = %request_id,
                operation,
                status,
                error_code,
                execution_elapsed_us = elapsed_micros(started),
                "local request execution recorded"
            );
        });
    }

    /// Queries one retained mutation identity without ever dispatching a
    /// command. A non-zero wait only observes an already-admitted execution.
    ///
    /// # Errors
    ///
    /// Returns a stable invalid-request error when the identity is not
    /// normalized or the requested wait exceeds the dispatcher bound.
    pub async fn reconcile_mutation(
        &self,
        request_id: &RequestId,
        wait: Duration,
    ) -> Result<MutationReconciliation, CuaError> {
        if !valid_request_id(request_id)
            || wait > Duration::from_millis(u64::from(self.max_request_timeout_ms))
        {
            return Err(public_error(
                ErrorCode::InvalidRequest,
                "reconciliation request_id or wait is outside the configured bound",
                false,
                Some("fix_reconciliation_request"),
            ));
        }
        let snapshot = {
            let mut ledger = self.ledger.lock().await;
            ledger.purge_expired(Instant::now());
            match ledger.entries.get(request_id) {
                None => ReconciliationSnapshot::Missing,
                Some(
                    RequestEntry::Pending {
                        is_mutation: false, ..
                    }
                    | RequestEntry::Complete {
                        is_mutation: false, ..
                    },
                ) => ReconciliationSnapshot::NotMutation,
                Some(RequestEntry::Pending { response, .. }) => {
                    ReconciliationSnapshot::Pending(response.subscribe())
                }
                Some(RequestEntry::Complete { response, .. }) => {
                    ReconciliationSnapshot::Complete(response.clone())
                }
            }
        };
        Ok(match snapshot {
            ReconciliationSnapshot::Missing => self.reconciliation(
                request_id.clone(),
                MutationAdmission::Unknown,
                MutationDisposition::Unknown,
            ),
            ReconciliationSnapshot::NotMutation => self.reconciliation(
                request_id.clone(),
                MutationAdmission::Admitted,
                MutationDisposition::NotMutation,
            ),
            ReconciliationSnapshot::Complete(response) => {
                self.reconciliation_from_response(*response)
            }
            ReconciliationSnapshot::Pending(receiver) => {
                if let Some(response) = wait_for_response(receiver, Instant::now() + wait).await {
                    self.reconciliation_from_response(response)
                } else {
                    self.reconciliation(
                        request_id.clone(),
                        MutationAdmission::Admitted,
                        MutationDisposition::Pending,
                    )
                }
            }
        })
    }

    fn reconciliation(
        &self,
        request_id: RequestId,
        admission: MutationAdmission,
        disposition: MutationDisposition,
    ) -> MutationReconciliation {
        MutationReconciliation {
            request_id,
            runtime_epoch: self.runtime_epoch.clone(),
            worker_epoch: None,
            admission,
            disposition,
            dispatched: None,
            effect_status: None,
            evidence_kind: None,
            error_code: None,
            fresh_observation_required: false,
        }
    }

    fn reconciliation_from_response(&self, response: ResponseEnvelope) -> MutationReconciliation {
        let mut result = self.reconciliation(
            response.request_id,
            MutationAdmission::Admitted,
            MutationDisposition::Succeeded,
        );
        match response.outcome {
            ResponseOutcome::Success {
                result: CommandResult::ActionPerformed(output),
            } => {
                result.dispatched = Some(output.dispatched);
                result.effect_status = Some(output.effect_status);
                result.evidence_kind = Some(output.evidence_kind);
                result.fresh_observation_required = output.observation_invalidated;
            }
            ResponseOutcome::Success {
                result: CommandResult::ClipboardWritten(output),
            } => {
                result.dispatched = Some(output.dispatched);
                result.effect_status = Some(output.effect_status);
                result.evidence_kind = Some(output.evidence_kind);
            }
            ResponseOutcome::Success {
                result: CommandResult::ApplicationLaunched(output),
            } => {
                result.dispatched = Some(output.dispatched);
                result.fresh_observation_required = true;
            }
            ResponseOutcome::Success { .. } => {
                result.disposition = MutationDisposition::NotMutation;
            }
            ResponseOutcome::Error { error } => {
                result.disposition = match error.mutation_status {
                    MutationStatus::NotDispatched => MutationDisposition::NotDispatched,
                    MutationStatus::Indeterminate => MutationDisposition::Indeterminate,
                    MutationStatus::NotApplicable => MutationDisposition::NotMutation,
                };
                result.error_code = Some(error.code);
                result.fresh_observation_required =
                    error.mutation_status == MutationStatus::Indeterminate;
            }
        }
        result
    }
}

enum ReconciliationSnapshot {
    Missing,
    NotMutation,
    Pending(watch::Receiver<Option<ResponseEnvelope>>),
    Complete(Box<ResponseEnvelope>),
}

enum BeginRequest {
    Execute(watch::Receiver<Option<ResponseEnvelope>>),
    Replay(Box<ResponseEnvelope>),
    Wait(watch::Receiver<Option<ResponseEnvelope>>),
    Busy,
    Conflict,
}

struct RequestLedger {
    entries: HashMap<RequestId, RequestEntry>,
    inflight_requests: usize,
    max_inflight_requests: usize,
    max_completed_requests: usize,
    completed_request_ttl: Duration,
}

impl RequestLedger {
    fn has_capacity(&self, closing: Option<&SessionId>, reserve: usize) -> bool {
        let in_flight = self.inflight_requests;
        let retained = self.entries.len();
        if in_flight < self.max_inflight_requests && retained < self.max_completed_requests {
            return true;
        }
        // An admitted action can outlive its caller. Leave room for a stop
        // per active session without evicting its eventual reconciliation.
        let Some(id) = closing else { return false };
        in_flight < self.max_inflight_requests.saturating_add(reserve)
            && retained < self.max_completed_requests.saturating_add(reserve)
            && !self.entries.values().any(|entry| {
                matches!(entry, RequestEntry::Pending { closing: Some(other), .. } if other == id)
            })
    }

    fn purge_expired(&mut self, now: Instant) {
        self.entries.retain(|_, entry| {
            !matches!(entry, RequestEntry::Complete { expires_at, .. } if *expires_at <= now)
        });
    }
}

enum RequestEntry {
    Pending {
        digest: [u8; 32],
        closing: Option<SessionId>,
        is_mutation: bool,
        response: watch::Sender<Option<ResponseEnvelope>>,
    },
    Complete {
        digest: [u8; 32],
        is_mutation: bool,
        response: Box<ResponseEnvelope>,
        expires_at: Instant,
    },
}

async fn complete_request(
    ledger: &Mutex<RequestLedger>,
    request_id: RequestId,
    digest: [u8; 32],
    is_mutation: bool,
    response: ResponseEnvelope,
) {
    let mut ledger = ledger.lock().await;
    if let Some(RequestEntry::Pending {
        response: sender, ..
    }) = ledger.entries.remove(&request_id)
    {
        ledger.inflight_requests = ledger.inflight_requests.saturating_sub(1);
        sender.send_replace(Some(response.clone()));
    }
    let expires_at = Instant::now() + ledger.completed_request_ttl;
    ledger.entries.insert(
        request_id,
        RequestEntry::Complete {
            digest,
            is_mutation,
            response: Box::new(response),
            expires_at,
        },
    );
}

async fn wait_for_response(
    mut receiver: watch::Receiver<Option<ResponseEnvelope>>,
    deadline: Instant,
) -> Option<ResponseEnvelope> {
    if let Some(response) = receiver.borrow().clone() {
        return Some(response);
    }
    match tokio::time::timeout_at(deadline, receiver.changed()).await {
        Ok(Ok(())) => receiver.borrow().clone(),
        Ok(Err(_)) | Err(_) => None,
    }
}

fn deadline_exceeded(request_id: RequestId, is_mutation: bool) -> ResponseEnvelope {
    let mutation_status = if is_mutation {
        MutationStatus::Indeterminate
    } else {
        MutationStatus::NotApplicable
    };
    failure(
        request_id,
        public_error(
            ErrorCode::DeadlineExceeded,
            "request deadline elapsed; retry with the same request_id to reconcile",
            true,
            Some("retry_same_request_id"),
        )
        .with_mutation_status(mutation_status),
    )
}

fn command_digest(command: &Command) -> Option<[u8; 32]> {
    let bytes = Zeroizing::new(serde_json::to_vec(command).ok()?);
    let mut digest = Sha256::new();
    digest.update(bytes.as_slice());
    Some(digest.finalize().into())
}

fn operation_name(command: &Command) -> &'static str {
    match command {
        Command::GetCapabilities => "get_capabilities",
        Command::GetPermissionStatus => "get_permission_status",
        Command::DiscoverApplications => "discover_applications",
        Command::DiscoverLaunchableApplications => "discover_launchable_applications",
        Command::LaunchApplication(_) => "launch_application",
        Command::OpenSession(_) => "open_session",
        Command::CloseSession(_) => "close_session",
        Command::ListApps(_) => "list_apps",
        Command::ListWindows(_) => "list_windows",
        Command::ListDisplays(_) => "list_displays",
        Command::ObserveWindow(_) => "observe_window",
        Command::ObserveApplicationScene(_) => "observe_application_scene",
        Command::ObserveDisplay(_) => "observe_display",
        Command::ReadClipboard(_) => "read_clipboard",
        Command::WriteClipboard(_) => "write_clipboard",
        Command::PerformAction(_) => "perform_action",
        Command::ReconcileMutation(_) => "reconcile_mutation",
        Command::VerifyState(_) => "verify_state",
    }
}

fn is_mutation_command(command: &Command) -> bool {
    matches!(
        command,
        Command::PerformAction(_) | Command::LaunchApplication(_) | Command::WriteClipboard(_)
    )
}

fn valid_request_id(request_id: &RequestId) -> bool {
    let value = request_id.as_str();
    !value.is_empty()
        && value.len() <= MAX_REQUEST_ID_BYTES
        && value
            .bytes()
            .all(|byte| byte.is_ascii_alphanumeric() || matches!(byte, b'-' | b'_' | b'.' | b':'))
}

fn request_id_log_value(request_id: &RequestId) -> &str {
    if valid_request_id(request_id) {
        request_id.as_str()
    } else {
        "invalid"
    }
}

fn response_status(response: &ResponseEnvelope) -> (&'static str, &'static str) {
    match &response.outcome {
        ResponseOutcome::Success { .. } => ("success", "none"),
        ResponseOutcome::Error { error } => ("error", error_code_name(error.code)),
    }
}

fn error_code_name(code: ErrorCode) -> &'static str {
    match code {
        ErrorCode::UserActive => "user_active",
        ErrorCode::ProtocolMismatch => "protocol_mismatch",
        ErrorCode::Unauthorized => "unauthorized",
        ErrorCode::InvalidRequest => "invalid_request",
        ErrorCode::Busy => "busy",
        ErrorCode::DeadlineExceeded => "deadline_exceeded",
        ErrorCode::SessionUnavailable => "session_unavailable",
        ErrorCode::StaleDiscovery => "stale_discovery",
        ErrorCode::CapabilityDenied => "capability_denied",
        ErrorCode::ReferenceNotFound => "reference_not_found",
        ErrorCode::StaleObservation => "stale_observation",
        ErrorCode::StaleClipboard => "stale_clipboard",
        ErrorCode::PermissionRequired => "permission_required",
        ErrorCode::Unsupported => "unsupported",
        ErrorCode::ForegroundRequired => "foreground_required",
        ErrorCode::TargetUnavailable => "target_unavailable",
        ErrorCode::TargetUnresponsive => "target_unresponsive",
        ErrorCode::DriverFailure => "driver_failure",
        ErrorCode::Internal => "internal",
    }
}

fn elapsed_micros(started: Instant) -> u64 {
    u64::try_from(started.elapsed().as_micros()).unwrap_or(u64::MAX)
}

pub(crate) fn public_error(
    code: ErrorCode,
    message: &str,
    retryable: bool,
    recovery_action: Option<&str>,
) -> CuaError {
    CuaError {
        code,
        message: message.to_owned(),
        retryable,
        recovery_action: recovery_action.map(str::to_owned),
        mutation_status: MutationStatus::NotApplicable,
    }
}

fn pre_admission_failure(
    request_id: RequestId,
    error: CuaError,
    is_mutation: bool,
) -> ResponseEnvelope {
    let status = if is_mutation {
        MutationStatus::NotDispatched
    } else {
        MutationStatus::NotApplicable
    };
    failure(request_id, error.with_mutation_status(status))
}

pub(crate) fn failure(request_id: RequestId, error: CuaError) -> ResponseEnvelope {
    ResponseEnvelope {
        protocol_version: PROTOCOL_VERSION.to_owned(),
        request_id,
        outcome: ResponseOutcome::Error { error },
    }
}

#[cfg(test)]
mod tests {
    use std::path::PathBuf;
    use std::sync::atomic::{AtomicU64, AtomicUsize, Ordering};
    use std::time::Duration;

    use async_trait::async_trait;
    use nexus_cua_protocol::{
        AccessibilityMode, CaptureMode, DriverCapabilities, InputRoute, LaunchApplicationInput,
        LaunchRef, MutationDisposition, PermissionState, PermissionStatus, Platform,
        ReconcileMutationInput, StatePredicate,
    };
    use nexus_cua_runtime::{
        DesktopDriver, DriverAction, DriverActionOutput, DriverApplication, DriverError,
        DriverErrorKind, DriverObservation, DriverVerification, DriverWindow, RuntimeConfig,
    };

    use super::*;

    static NEXT_TEST_ROOT: AtomicU64 = AtomicU64::new(1);

    struct CountingDriver {
        calls: AtomicUsize,
        delay: Duration,
    }

    #[async_trait]
    impl DesktopDriver for CountingDriver {
        async fn capabilities(&self) -> Result<DriverCapabilities, DriverError> {
            self.calls.fetch_add(1, Ordering::SeqCst);
            tokio::time::sleep(self.delay).await;
            Ok(DriverCapabilities {
                observe_after: false,
                action_limits: nexus_cua_protocol::ActionLimits::default(),
                protocol_version: PROTOCOL_VERSION.to_owned(),
                runtime_version: "test".to_owned(),
                platform: Platform::Unsupported,
                primary_modifier: "unsupported".to_owned(),
                capture_modes: vec![CaptureMode::Window],
                accessibility_tree: false,
                input_routes: vec![InputRoute::Foreground],
                application_lifecycle: Vec::new(),
                clipboard: Vec::new(),
                actions: Vec::new(),
            })
        }

        async fn permission_status(&self) -> Result<PermissionStatus, DriverError> {
            Ok(PermissionStatus {
                screen_capture: PermissionState::Unknown,
                accessibility: PermissionState::Unknown,
                input_control: PermissionState::Unknown,
            })
        }

        async fn list_applications(&self) -> Result<Vec<DriverApplication>, DriverError> {
            Ok(Vec::new())
        }

        async fn list_windows(
            &self,
            _application_keys: &[String],
        ) -> Result<Vec<DriverWindow>, DriverError> {
            Ok(Vec::new())
        }

        async fn observe_window(
            &self,
            _window: &DriverWindow,
            _include_screenshot: bool,
            _accessibility: AccessibilityMode,
        ) -> Result<DriverObservation, DriverError> {
            Err(unexpected_call())
        }

        async fn observation_is_current(
            &self,
            _window: &DriverWindow,
            _fingerprint: &str,
        ) -> Result<bool, DriverError> {
            Err(unexpected_call())
        }

        async fn perform_action(
            &self,
            _window: &DriverWindow,
            _action: DriverAction,
            _allow_foreground: bool,
            _restore_foreground: bool,
        ) -> Result<DriverActionOutput, DriverError> {
            Err(unexpected_call())
        }

        async fn verify_state(
            &self,
            _window: &DriverWindow,
            _predicate: &StatePredicate,
        ) -> Result<DriverVerification, DriverError> {
            Err(unexpected_call())
        }
    }

    #[tokio::test]
    async fn concurrent_identical_requests_execute_once() {
        let (dispatcher, driver, root) = dispatcher(Duration::from_millis(30));
        let request = request("request-concurrent", 500, Command::GetCapabilities);
        let (first, second) = tokio::join!(
            dispatcher.dispatch(request.clone()),
            dispatcher.dispatch(request)
        );

        assert!(matches!(first.outcome, ResponseOutcome::Success { .. }));
        assert!(matches!(second.outcome, ResponseOutcome::Success { .. }));
        assert_eq!(driver.calls.load(Ordering::SeqCst), 1);
        cleanup(root);
    }

    #[tokio::test]
    async fn timed_out_request_can_reconcile_with_a_longer_wait() {
        let (dispatcher, driver, root) = dispatcher(Duration::from_millis(40));
        let first = dispatcher
            .dispatch(request("request-timeout", 5, Command::GetCapabilities))
            .await;
        assert_error_code(&first, ErrorCode::DeadlineExceeded);

        let reconciled = dispatcher
            .dispatch(request("request-timeout", 500, Command::GetCapabilities))
            .await;
        assert!(matches!(
            reconciled.outcome,
            ResponseOutcome::Success { .. }
        ));
        assert_eq!(driver.calls.load(Ordering::SeqCst), 1);
        cleanup(root);
    }

    #[tokio::test]
    async fn reconciliation_command_reads_mutation_ledger_without_redispatch() {
        let (dispatcher, driver, root) = dispatcher(Duration::ZERO);
        let mutation_id = RequestId::new("mutation-reconcile-fixture");
        let original = dispatcher
            .dispatch(request(
                mutation_id.as_str(),
                500,
                Command::LaunchApplication(LaunchApplicationInput {
                    launch_ref: LaunchRef::new("missing-launch-ref"),
                    allow_foreground_activation: false,
                }),
            ))
            .await;
        assert!(matches!(original.outcome, ResponseOutcome::Error { .. }));

        let reconciled = dispatcher
            .dispatch(request(
                "reconcile-call",
                500,
                Command::ReconcileMutation(ReconcileMutationInput {
                    request_id: mutation_id.clone(),
                    wait_ms: 0,
                }),
            ))
            .await;
        let ResponseOutcome::Success {
            result: CommandResult::MutationReconciled(result),
        } = reconciled.outcome
        else {
            panic!("expected mutation reconciliation result");
        };
        assert_eq!(result.request_id, mutation_id);
        assert_eq!(result.disposition, MutationDisposition::NotDispatched);
        assert!(result.runtime_epoch.starts_with("runtime_"));
        assert!(result.worker_epoch.is_none());
        assert_eq!(driver.calls.load(Ordering::SeqCst), 0);
        cleanup(root);
    }

    #[test]
    fn admitted_mutation_deadline_is_indeterminate() {
        let response = deadline_exceeded(RequestId::new("mutation-timeout"), true);
        assert_error(
            &response,
            ErrorCode::DeadlineExceeded,
            MutationStatus::Indeterminate,
        );
    }

    #[test]
    fn rejected_mutation_is_not_dispatched() {
        let response = pre_admission_failure(
            RequestId::new("mutation-rejected"),
            public_error(ErrorCode::Busy, "busy", true, Some("retry_after_capacity")),
            true,
        );
        assert_error(&response, ErrorCode::Busy, MutationStatus::NotDispatched);
    }

    #[tokio::test]
    async fn reused_request_id_with_different_command_fails_closed() {
        let (dispatcher, driver, root) = dispatcher(Duration::from_millis(40));
        let first = dispatcher
            .dispatch(request("request-conflict", 5, Command::GetCapabilities))
            .await;
        let conflict = dispatcher
            .dispatch(request(
                "request-conflict",
                500,
                Command::GetPermissionStatus,
            ))
            .await;

        assert_error_code(&first, ErrorCode::DeadlineExceeded);
        assert_error_code(&conflict, ErrorCode::InvalidRequest);
        assert_eq!(driver.calls.load(Ordering::SeqCst), 1);
        cleanup(root);
    }

    #[tokio::test]
    async fn request_identity_is_bounded_before_ledger_admission() {
        let (dispatcher, driver, root) = dispatcher(Duration::ZERO);
        let response = dispatcher
            .dispatch(request("invalid\nrequest", 500, Command::GetCapabilities))
            .await;

        assert_error_code(&response, ErrorCode::InvalidRequest);
        assert_eq!(driver.calls.load(Ordering::SeqCst), 0);
        cleanup(root);
    }

    #[tokio::test]
    async fn protocol_mismatch_returns_readable_current_envelope() {
        let (dispatcher, driver, root) = dispatcher(Duration::ZERO);
        let mut mismatched = request("request-protocol-mismatch", 500, Command::GetCapabilities);
        mismatched.protocol_version = "nexus.cua.v0".to_owned();

        let response = dispatcher.dispatch(mismatched).await;

        assert_eq!(response.protocol_version, PROTOCOL_VERSION);
        assert_error_code(&response, ErrorCode::ProtocolMismatch);
        assert_eq!(driver.calls.load(Ordering::SeqCst), 0);
        cleanup(root);
    }

    #[tokio::test]
    async fn distinct_inflight_requests_are_bounded_before_execution() {
        let (dispatcher, driver, root) =
            dispatcher_with_inflight_limit(Duration::from_millis(30), 1);
        let first_dispatcher = Arc::clone(&dispatcher);
        let first = tokio::spawn(async move {
            first_dispatcher
                .dispatch(request("request-first", 500, Command::GetCapabilities))
                .await
        });
        loop {
            let admitted = dispatcher
                .ledger
                .lock()
                .await
                .entries
                .values()
                .any(|entry| matches!(entry, RequestEntry::Pending { .. }));
            if admitted {
                break;
            }
            tokio::task::yield_now().await;
        }

        let rejected = dispatcher
            .dispatch(request("request-second", 500, Command::GetCapabilities))
            .await;
        assert_error_code(&rejected, ErrorCode::Busy);
        let completed = first.await.expect("join first request");
        assert!(matches!(completed.outcome, ResponseOutcome::Success { .. }));
        assert_eq!(driver.calls.load(Ordering::SeqCst), 1);
        cleanup(root);
    }

    #[tokio::test(start_paused = true)]
    async fn stop_can_revoke_a_live_session_while_both_request_limits_are_full() {
        use nexus_cua_protocol::{
            CapabilityManifest, OpenSessionInput, PermissionMode, SessionInput,
        };

        let (dispatcher, driver, root) =
            dispatcher_with_limits(Duration::from_secs(2), 1, 2, Duration::from_secs(600));
        let open = Command::OpenSession(OpenSessionInput {
            manifest: CapabilityManifest {
                mode: PermissionMode::ReadOnly,
                application_refs: vec![],
                allowed_actions: vec![],
                allow_foreground_input: false,
                restore_foreground_after_input: false,
                allow_display_capture: true,
                allow_clipboard_read: false,
                allow_clipboard_write: false,
                ttl_seconds: 60,
            },
        });
        let opened = dispatcher.dispatch(request("open", 500, open)).await;
        let ResponseOutcome::Success {
            result: CommandResult::SessionOpened(session),
        } = opened.outcome
        else {
            panic!("session did not open")
        };
        let input = SessionInput {
            session_id: session.session_id,
        };
        let stop = Command::CloseSession(input.clone());

        // Leave one ordinary call running after its caller stops waiting.
        let slow = dispatcher
            .dispatch(request("slow", 5, Command::GetCapabilities))
            .await;
        assert_error_code(&slow, ErrorCode::DeadlineExceeded);
        let ordinary = dispatcher
            .dispatch(request("read", 500, Command::GetPermissionStatus))
            .await;
        assert_error_code(&ordinary, ErrorCode::Busy);

        let mut unauthorized = request("stop", 500, stop.clone());
        unauthorized.authorization = AuthorizationToken::new("wrong");
        assert_error_code(
            &dispatcher.dispatch(unauthorized).await,
            ErrorCode::Unauthorized,
        );
        assert_error_code(
            &dispatcher
                .dispatch(request("open", 500, stop.clone()))
                .await,
            ErrorCode::InvalidRequest,
        );

        let (first, retry) = tokio::join!(
            dispatcher.dispatch(request("stop", 500, stop.clone())),
            dispatcher.dispatch(request("stop", 500, stop.clone()))
        );
        for response in [
            first,
            retry,
            dispatcher
                .dispatch(request("stop", 500, stop.clone()))
                .await,
        ] {
            assert!(matches!(
                response.outcome,
                ResponseOutcome::Success {
                    result: CommandResult::Acknowledged
                }
            ));
        }
        assert!(
            dispatcher
                .runtime
                .execute(Command::ListApps(input))
                .await
                .is_err()
        );
        assert_error_code(
            &dispatcher.dispatch(request("other-stop", 500, stop)).await,
            ErrorCode::Busy,
        );
        // The old execution still owns its result. No new work displaced it.
        let waiting = dispatcher
            .dispatch(request("slow", 5, Command::GetCapabilities))
            .await;
        assert_error_code(&waiting, ErrorCode::DeadlineExceeded);
        tokio::time::advance(Duration::from_secs(3)).await;
        let result = dispatcher
            .dispatch(request("slow", 500, Command::GetCapabilities))
            .await;
        assert!(matches!(result.outcome, ResponseOutcome::Success { .. }));
        assert_eq!(driver.calls.load(Ordering::SeqCst), 1);
        cleanup(root);
    }

    #[tokio::test(start_paused = true)]
    async fn unexpired_reconciliation_result_is_not_evicted_for_new_mutation() {
        let horizon = Duration::from_secs(10 * 60);
        let (dispatcher, driver, root) = dispatcher_with_limits(Duration::ZERO, 1, 1, horizon);
        let completed = dispatcher
            .dispatch(request("request-completed", 500, Command::GetCapabilities))
            .await;
        assert!(matches!(completed.outcome, ResponseOutcome::Success { .. }));

        let rejected = dispatcher
            .dispatch(request(
                "request-mutation",
                500,
                Command::CloseSession(nexus_cua_protocol::SessionInput {
                    session_id: nexus_cua_protocol::SessionId::new("session-old"),
                }),
            ))
            .await;
        assert_error_code(&rejected, ErrorCode::Busy);

        tokio::time::advance(horizon + Duration::from_secs(1)).await;
        let admitted = dispatcher
            .dispatch(request(
                "request-after-horizon",
                500,
                Command::GetCapabilities,
            ))
            .await;
        assert!(matches!(admitted.outcome, ResponseOutcome::Success { .. }));
        assert_eq!(driver.calls.load(Ordering::SeqCst), 2);
        cleanup(root);
    }

    fn dispatcher(delay: Duration) -> (Arc<Dispatcher>, Arc<CountingDriver>, PathBuf) {
        dispatcher_with_inflight_limit(delay, 64)
    }

    fn dispatcher_with_inflight_limit(
        delay: Duration,
        max_inflight_requests: usize,
    ) -> (Arc<Dispatcher>, Arc<CountingDriver>, PathBuf) {
        dispatcher_with_limits(
            delay,
            max_inflight_requests,
            64,
            Duration::from_secs(10 * 60),
        )
    }

    fn dispatcher_with_limits(
        delay: Duration,
        max_inflight_requests: usize,
        max_completed_requests: usize,
        completed_request_ttl: Duration,
    ) -> (Arc<Dispatcher>, Arc<CountingDriver>, PathBuf) {
        let root = std::env::temp_dir().join(format!(
            "nexus-cua-transport-{}-{}",
            std::process::id(),
            NEXT_TEST_ROOT.fetch_add(1, Ordering::Relaxed)
        ));
        let driver = Arc::new(CountingDriver {
            calls: AtomicUsize::new(0),
            delay,
        });
        let runtime = Arc::new(
            Runtime::new(driver.clone(), RuntimeConfig::new(&root)).expect("create test runtime"),
        );
        let token = AuthorizationToken::new("0123456789abcdef0123456789abcdef");
        let dispatcher = Arc::new(
            Dispatcher::new(
                runtime,
                &token,
                max_inflight_requests,
                max_completed_requests,
                completed_request_ttl,
                1_000,
            )
            .expect("create test dispatcher"),
        );
        (dispatcher, driver, root)
    }

    fn request(request_id: &str, timeout_ms: u32, command: Command) -> RequestEnvelope {
        RequestEnvelope {
            protocol_version: PROTOCOL_VERSION.to_owned(),
            request_id: RequestId::new(request_id),
            timeout_ms,
            authorization: AuthorizationToken::new("0123456789abcdef0123456789abcdef"),
            command,
        }
    }

    fn assert_error_code(response: &ResponseEnvelope, expected: ErrorCode) {
        let ResponseOutcome::Error { error } = &response.outcome else {
            panic!("expected error response");
        };
        assert_eq!(error.code, expected);
    }

    fn assert_error(
        response: &ResponseEnvelope,
        expected_code: ErrorCode,
        expected_mutation_status: MutationStatus,
    ) {
        let ResponseOutcome::Error { error } = &response.outcome else {
            panic!("expected error response");
        };
        assert_eq!(error.code, expected_code);
        assert_eq!(error.mutation_status, expected_mutation_status);
    }

    fn unexpected_call() -> DriverError {
        DriverError::new(
            DriverErrorKind::Platform,
            "unexpected test driver operation",
        )
    }

    fn cleanup(root: PathBuf) {
        let _ = std::fs::remove_dir_all(root);
    }
}
