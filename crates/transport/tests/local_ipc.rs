//! End-to-end local IPC smoke contract on each supported operating system.

#![cfg(any(unix, windows))]

use std::path::Path;
use std::sync::Arc;

use async_trait::async_trait;
use nexus_cua_protocol::{
    AccessibilityMode, AuthorizationToken, CaptureMode, Command, DriverCapabilities, InputRoute,
    PROTOCOL_VERSION, PermissionState, PermissionStatus, Platform, RequestEnvelope, RequestId,
    ResponseOutcome, StatePredicate,
};
use nexus_cua_runtime::{
    DesktopDriver, DriverAction, DriverActionOutput, DriverApplication, DriverError,
    DriverObservation, DriverVerification, DriverWindow, Runtime, RuntimeConfig,
};
use nexus_cua_transport::{Dispatcher, LocalEndpoint, ServerConfig, request, serve_until_ready};
use tokio::sync::oneshot;
use uuid::Uuid;

struct CapabilityDriver;

#[async_trait]
impl DesktopDriver for CapabilityDriver {
    async fn capabilities(&self) -> Result<DriverCapabilities, DriverError> {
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
        unreachable!("smoke test requests capabilities only")
    }

    async fn observation_is_current(
        &self,
        _window: &DriverWindow,
        _fingerprint: &str,
    ) -> Result<bool, DriverError> {
        unreachable!("smoke test requests capabilities only")
    }

    async fn perform_action(
        &self,
        _window: &DriverWindow,
        _action: DriverAction,
        _allow_foreground: bool,
        _restore_foreground: bool,
    ) -> Result<DriverActionOutput, DriverError> {
        unreachable!("smoke test requests capabilities only")
    }

    async fn verify_state(
        &self,
        _window: &DriverWindow,
        _predicate: &StatePredicate,
    ) -> Result<DriverVerification, DriverError> {
        unreachable!("smoke test requests capabilities only")
    }
}

#[tokio::test]
async fn serves_one_authenticated_request_over_native_local_ipc() {
    exercise_endpoint(false).await;
}

#[cfg(unix)]
#[tokio::test]
async fn stop_reaches_the_runtime_with_all_ordinary_connections_occupied() {
    tokio::time::timeout(std::time::Duration::from_secs(5), exercise_endpoint(true))
        .await
        .expect("bounded local stop");
}

async fn exercise_endpoint(saturate: bool) {
    let identity = Uuid::new_v4().simple().to_string();
    let root = std::env::temp_dir().join(format!("nexus-cua-ipc-{identity}"));
    std::fs::create_dir_all(&root).expect("create test root");
    let endpoint = test_endpoint(&root, &identity);
    let token = AuthorizationToken::new("0123456789abcdef0123456789abcdef");
    let runtime = Arc::new(
        Runtime::new(
            Arc::new(CapabilityDriver),
            RuntimeConfig::new(root.join("artifacts")),
        )
        .expect("create runtime"),
    );
    let config = ServerConfig::new(endpoint.clone());
    let dispatcher = Arc::new(
        Dispatcher::new(
            runtime,
            &token,
            config.max_inflight_requests,
            config.max_completed_requests,
            config.completed_request_ttl,
            config.max_request_timeout_ms,
        )
        .expect("create dispatcher"),
    );
    let (ready_tx, ready_rx) = oneshot::channel();
    let (shutdown_tx, shutdown_rx) = oneshot::channel();
    let server = tokio::spawn(async move {
        serve_until_ready(dispatcher, config, ready_tx, async {
            let _ = shutdown_rx.await;
        })
        .await
    });
    match ready_rx.await {
        Ok(()) => {}
        Err(error) => panic!(
            "local endpoint startup signal failed ({error}): {:?}",
            server.await.expect("join failed local server")
        ),
    }
    let envelope = RequestEnvelope {
        protocol_version: PROTOCOL_VERSION.to_owned(),
        request_id: RequestId::new(format!("request_{identity}")),
        timeout_ms: 1_000,
        authorization: token,
        command: Command::GetCapabilities,
    };

    if saturate {
        #[cfg(unix)]
        exercise_stop(&endpoint, envelope).await;
    } else {
        let response = request(&endpoint, &envelope, 1024 * 1024)
            .await
            .expect("request native local endpoint");
        assert!(matches!(response.outcome, ResponseOutcome::Success { .. }));
    }

    shutdown_tx.send(()).expect("signal server shutdown");
    server
        .await
        .expect("join local server")
        .expect("stop local server");
    #[cfg(unix)]
    assert!(!Path::new(endpoint.as_str()).exists());
    let _ = std::fs::remove_dir_all(root);
}

fn test_endpoint(_root: &Path, identity: &str) -> LocalEndpoint {
    #[cfg(windows)]
    let value = format!(r"\\.\pipe\nexus-cua-test-{identity}");
    #[cfg(unix)]
    let value = format!("/tmp/nxc-{}-{}.sock", std::process::id(), &identity[..8]);
    LocalEndpoint::new(value).expect("create local endpoint")
}

#[cfg(unix)]
async fn exercise_stop(endpoint: &LocalEndpoint, mut message: RequestEnvelope) {
    use nexus_cua_protocol::{
        CapabilityManifest, CommandResult, OpenSessionInput, PermissionMode, SessionInput,
    };
    use tokio::io::{AsyncReadExt, AsyncWriteExt};

    message.command = Command::OpenSession(OpenSessionInput {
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
    // Replay one harmless request on each connection. The replies prove
    // each socket has actually been accepted and is holding its permit.
    let payload = serde_json::to_vec(&message).unwrap();
    let mut ordinary = Vec::new();
    let mut session = None;
    for _ in 0..64 {
        let mut stream = tokio::net::UnixStream::connect(endpoint.as_str())
            .await
            .unwrap();
        stream
            .write_u32(u32::try_from(payload.len()).unwrap())
            .await
            .unwrap();
        stream.write_all(&payload).await.unwrap();
        let size = stream.read_u32().await.unwrap();
        assert!(size < 4096);
        let mut reply = vec![0; size as usize];
        stream.read_exact(&mut reply).await.unwrap();
        let response: nexus_cua_protocol::ResponseEnvelope =
            serde_json::from_slice(&reply).unwrap();
        let ResponseOutcome::Success {
            result: CommandResult::SessionOpened(opened),
        } = response.outcome
        else {
            panic!("expected session")
        };
        session = Some(opened.session_id);
        ordinary.push(stream);
    }
    message.request_id = RequestId::new("ordinary");
    message.command = Command::GetCapabilities;
    assert!(request(endpoint, &message, 4096).await.is_err());
    message.request_id = RequestId::new("stop");
    message.command = Command::CloseSession(SessionInput {
        session_id: session.unwrap(),
    });
    let response = request(endpoint, &message, 4096).await.unwrap();
    assert!(matches!(
        response.outcome,
        ResponseOutcome::Success {
            result: CommandResult::Acknowledged
        }
    ));
    drop(ordinary);
}
