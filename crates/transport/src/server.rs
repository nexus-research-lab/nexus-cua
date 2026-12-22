//! Concurrent local socket and named-pipe server.

use std::future::Future;
use std::sync::Arc;

use nexus_cua_protocol::{Command, ErrorCode, RequestEnvelope, RequestId, ResponseEnvelope};
use tokio::io::{AsyncRead, AsyncWrite};
use tokio::sync::{Semaphore, oneshot};
use tracing::{debug, info, warn};

use crate::dispatcher::{failure, public_error};
use crate::frame::{read_frame, write_frame};
use crate::{Dispatcher, ServerConfig, TransportError};

const MAX_CONNECTIONS: usize = 64;
const STOP_CONNECTIONS: usize = 2;
const STOP_FRAME_BYTES: usize = 32 * 1024;
const STOP_CONNECTION_TIMEOUT: std::time::Duration = std::time::Duration::from_secs(1);

struct Connections {
    ordinary: Arc<Semaphore>,
    stop: Arc<Semaphore>,
}

impl Connections {
    fn new() -> Self {
        Self {
            ordinary: Arc::new(Semaphore::new(MAX_CONNECTIONS)),
            stop: Arc::new(Semaphore::new(STOP_CONNECTIONS)),
        }
    }

    fn accept<S>(&self, stream: S, dispatcher: &Arc<Dispatcher>, max_frame_bytes: usize)
    where
        S: AsyncRead + AsyncWrite + Unpin + Send + 'static,
    {
        let (permit, stop_only) = if let Ok(permit) = self.ordinary.clone().try_acquire_owned() {
            (permit, false)
        } else if let Ok(permit) = self.stop.clone().try_acquire_owned() {
            (permit, true)
        } else {
            warn!(
                max_connections = MAX_CONNECTIONS,
                "rejected excess local connection"
            );
            return;
        };
        let dispatcher = Arc::clone(dispatcher);
        tokio::spawn(async move {
            let _permit = permit;
            let result = if stop_only {
                // Ordinary traffic must never spill into the stop budget. In
                // particular a partial frame cannot pin this slot indefinitely.
                let task = serve_connection(
                    stream,
                    dispatcher,
                    max_frame_bytes.min(STOP_FRAME_BYTES),
                    true,
                );
                let Ok(result) = tokio::time::timeout(STOP_CONNECTION_TIMEOUT, task).await else {
                    return;
                };
                result
            } else {
                serve_connection(stream, dispatcher, max_frame_bytes, false).await
            };
            if let Err(error) = result {
                debug!(reason = %error, "local Computer Use connection closed with error");
            }
        });
    }
}

#[cfg(unix)]
struct UnixSocketGuard(std::path::PathBuf);

#[cfg(unix)]
impl Drop for UnixSocketGuard {
    fn drop(&mut self) {
        if let Err(error) = std::fs::remove_file(&self.0)
            && error.kind() != std::io::ErrorKind::NotFound
        {
            warn!(path = %self.0.display(), reason = %error, "failed to remove local socket");
        }
    }
}

/// Serves until the supplied shutdown future resolves.
///
/// # Errors
///
/// Returns an error when configuration is invalid or the private local
/// endpoint cannot be created or accepted.
pub async fn serve_until<F>(
    dispatcher: Arc<Dispatcher>,
    config: ServerConfig,
    shutdown: F,
) -> Result<(), TransportError>
where
    F: Future<Output = ()> + Send,
{
    serve_until_inner(dispatcher, config, None, shutdown).await
}

/// Serves until shutdown and signals only after the private endpoint is bound
/// and its owner-only access policy has been applied.
///
/// # Errors
///
/// Returns an error when configuration is invalid or the private local
/// endpoint cannot be created or accepted. The ready channel closes without a
/// value if startup fails before the endpoint is safe to connect.
pub async fn serve_until_ready<F>(
    dispatcher: Arc<Dispatcher>,
    config: ServerConfig,
    ready: oneshot::Sender<()>,
    shutdown: F,
) -> Result<(), TransportError>
where
    F: Future<Output = ()> + Send,
{
    serve_until_inner(dispatcher, config, Some(ready), shutdown).await
}

async fn serve_until_inner<F>(
    dispatcher: Arc<Dispatcher>,
    config: ServerConfig,
    ready: Option<oneshot::Sender<()>>,
    shutdown: F,
) -> Result<(), TransportError>
where
    F: Future<Output = ()> + Send,
{
    config.validate()?;

    #[cfg(unix)]
    return serve_unix(dispatcher, config, ready, shutdown).await;

    #[cfg(windows)]
    return serve_windows(dispatcher, config, ready, shutdown).await;

    #[cfg(not(any(unix, windows)))]
    Err(TransportError::InvalidConfiguration(
        "local transport is supported only on Unix and Windows".to_owned(),
    ))
}

async fn serve_connection<S>(
    mut stream: S,
    dispatcher: Arc<Dispatcher>,
    max_frame_bytes: usize,
    stop_only: bool,
) -> Result<(), TransportError>
where
    S: AsyncRead + AsyncWrite + Unpin,
{
    loop {
        let Some(payload) = read_frame(&mut stream, max_frame_bytes).await? else {
            return Ok(());
        };
        let response = match serde_json::from_slice::<RequestEnvelope>(&payload) {
            Ok(request) if stop_only && !matches!(request.command, Command::CloseSession(_)) => {
                return Ok(());
            }
            Ok(request) => dispatcher.dispatch(request).await,
            Err(error) => {
                // serde_json messages can quote rejected values, including
                // typed text, so log only the category and position.
                warn!(
                    category = ?error.classify(),
                    line = error.line(),
                    column = error.column(),
                    "rejected malformed local request"
                );
                malformed_response()
            }
        };
        let payload = serde_json::to_vec(&response)?;
        write_frame(&mut stream, &payload, max_frame_bytes).await?;
        if stop_only {
            return Ok(());
        }
    }
}

fn malformed_response() -> ResponseEnvelope {
    failure(
        RequestId::new("unparsed"),
        public_error(
            ErrorCode::InvalidRequest,
            "request payload does not match the closed protocol schema",
            false,
            Some("fix_request_payload"),
        ),
    )
}

#[cfg(unix)]
async fn serve_unix<F>(
    dispatcher: Arc<Dispatcher>,
    config: ServerConfig,
    ready: Option<oneshot::Sender<()>>,
    shutdown: F,
) -> Result<(), TransportError>
where
    F: Future<Output = ()> + Send,
{
    use std::fs::Permissions;
    use std::os::unix::fs::PermissionsExt;
    use std::path::Path;

    let path = Path::new(config.endpoint.as_str());
    if path.exists() {
        return Err(TransportError::InvalidConfiguration(format!(
            "endpoint already exists: {}",
            path.display()
        )));
    }
    let listener = tokio::net::UnixListener::bind(path)?;
    std::fs::set_permissions(path, Permissions::from_mode(0o600))?;
    let _guard = UnixSocketGuard(path.to_path_buf());
    let connections = Connections::new();
    info!(endpoint = %config.endpoint, "local Computer Use service ready");
    if let Some(ready) = ready {
        let _ = ready.send(());
    }
    tokio::pin!(shutdown);
    loop {
        tokio::select! {
            biased;
            () = &mut shutdown => {
                info!("local Computer Use service stopping");
                return Ok(());
            }
            accepted = listener.accept() => {
                let (stream, _) = accepted?;
                connections.accept(stream, &dispatcher, config.max_frame_bytes);
            }
        }
    }
}

#[cfg(windows)]
async fn serve_windows<F>(
    dispatcher: Arc<Dispatcher>,
    config: ServerConfig,
    ready: Option<oneshot::Sender<()>>,
    shutdown: F,
) -> Result<(), TransportError>
where
    F: Future<Output = ()> + Send,
{
    use crate::windows_security::PipeSecurity;

    let mut first = true;
    let connections = Connections::new();
    let mut security = PipeSecurity::owner_only()?;
    let mut server = security.create_pipe(
        config.endpoint.as_str(),
        first,
        MAX_CONNECTIONS + STOP_CONNECTIONS + 1,
    )?;
    info!(endpoint = %config.endpoint, "local Computer Use service ready");
    if let Some(ready) = ready {
        let _ = ready.send(());
    }
    tokio::pin!(shutdown);
    loop {
        tokio::select! {
            biased;
            () = &mut shutdown => {
                info!("local Computer Use service stopping");
                return Ok(());
            }
            connected = server.connect() => {
                connected?;
                let stream = server;
                first = false;
                connections.accept(stream, &dispatcher, config.max_frame_bytes);
                server = security.create_pipe(
                    config.endpoint.as_str(),
                    first,
                    MAX_CONNECTIONS + STOP_CONNECTIONS + 1,
                )?;
            }
        }
    }
}
