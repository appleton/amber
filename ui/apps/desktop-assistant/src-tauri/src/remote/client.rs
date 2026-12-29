//! Native clients never follow redirects. Credentials and the optional trust
//! anchor belong to a single immutable origin for the lifetime of a connection.
use super::tunnel::{Route, LOOPBACK_ORIGIN};
use futures_util::future::Either;
use native_tls::TlsConnector;
use reqwest::{header, Client, Method, RequestBuilder, Response, Url};
use serde_json::{json, Value};
use std::time::Duration;
use tokio::net::TcpStream;
use tokio::process::{Child, ChildStdin, ChildStdout, Command};
use tokio_tungstenite::{
    client_async_tls_with_config, connect_async_tls_with_config,
    tungstenite::{client::IntoClientRequest, http::Request, protocol::WebSocketConfig},
    Connector, MaybeTlsStream, WebSocketStream,
};

// workspacefiles.MaxFileBytes of text can expand to six JSON bytes per input
// byte. Match the helper's socket allowance for the path and RPC envelope.
const MAX_MESSAGE_BYTES: usize = 6 * (20 << 20) + (64 << 10);

pub(super) type Socket = WebSocketStream<MaybeTlsStream<TcpStream>>;
type ProxyTls = tokio_native_tls::TlsStream<tokio::io::Join<ChildStdout, ChildStdin>>;
pub(super) type GitSocket = Either<Socket, WebSocketStream<ProxyTls>>;

// Keep the SSH process tied to the relay lifetime, including cancellation.
#[derive(Debug)]
pub(super) struct GitConnection {
    pub socket: GitSocket,
    _proxy: Option<Child>,
}

impl From<Socket> for GitConnection {
    fn from(socket: Socket) -> Self {
        Self {
            socket: Either::Left(socket),
            _proxy: None,
        }
    }
}

#[derive(Clone)]
pub(super) struct ClientOrigin {
    url: Url,
    http: Client,
    tls: TlsConnector,
    tunnel: Option<Route>,
}
impl ClientOrigin {
    pub fn new(address: &str, ca: Option<&str>) -> Result<Self, String> {
        Self::build(address, ca, None)
    }

    pub fn tunneled(address: &str, ca: &str, route: Route) -> Result<Self, String> {
        if address != LOOPBACK_ORIGIN {
            return Err("Invalid SSH tunnel origin".into());
        }
        Self::build(address, Some(ca), Some(route))
    }

    fn build(address: &str, ca: Option<&str>, tunnel: Option<Route>) -> Result<Self, String> {
        let url = Url::parse(address).map_err(|_| "Enter a valid HTTPS origin")?;
        if url.scheme() != "https"
            || url.host().is_none()
            || !url.username().is_empty()
            || url.password().is_some()
            || url.path() != "/"
            || url.query().is_some()
            || url.fragment().is_some()
        {
            return Err("Enter an HTTPS origin without a path, credentials or query".into());
        }
        let mut http = Client::builder()
            .tls_backend_native()
            .redirect(reqwest::redirect::Policy::none())
            .timeout(Duration::from_secs(15));
        let mut tls = TlsConnector::builder();
        if tunnel.is_some() {
            http = http.no_proxy();
        }
        if let Some(ca) = ca {
            let pem_bytes = ca.trim().as_bytes();
            if !pem_bytes.starts_with(b"-----BEGIN CERTIFICATE-----") {
                return Err("Expected a single CA certificate".into());
            }
            let (rest, pem) = x509_parser::pem::parse_x509_pem(pem_bytes)
                .map_err(|_| "Invalid CA certificate")?;
            let (trailing, certificate) = x509_parser::parse_x509_certificate(&pem.contents)
                .map_err(|_| "Invalid CA certificate")?;
            if !rest.is_empty()
                || !trailing.is_empty()
                || pem.label != "CERTIFICATE"
                || !certificate
                    .basic_constraints()
                    .map_err(|_| "Invalid CA certificate")?
                    .is_some_and(|constraints| constraints.value.ca)
            {
                return Err("Expected a single CA certificate".into());
            }
            tls.disable_built_in_roots(true);
            http = http.tls_certs_only([reqwest::Certificate::from_der(&pem.contents)
                .map_err(|_| "Invalid CA certificate")?]);
            tls.add_root_certificate(
                native_tls::Certificate::from_der(&pem.contents)
                    .map_err(|_| "Invalid CA certificate")?,
            );
        }
        Ok(Self {
            url,
            http: http.build().map_err(|_| "HTTPS initialization failed")?,
            tls: tls.build().map_err(|_| "TLS initialization failed")?,
            tunnel,
        })
    }
    fn route(&self, path: &str) -> Url {
        let mut url = self.url.clone();
        url.set_path(path);
        url
    }
    async fn request(&self, method: Method, path: &str) -> Result<RequestBuilder, String> {
        let mut url = self.route(path);
        if let Some(tunnel) = &self.tunnel {
            // The IP and verified TLS identity stay the same. Reqwest dials
            // the forwarded port while HTTP carries the server's authority.
            url.set_port(Some(tunnel.address().await?.port()))
                .expect("HTTPS port");
            let authority = self.url.authority();
            return Ok(self
                .http
                .request(method, url)
                .header(header::HOST, authority));
        }
        Ok(self.http.request(method, url))
    }

    pub async fn check_unauthenticated(&self) -> Result<(), String> {
        let response = self.request(Method::GET, "/api/me").await?
            .timeout(Duration::from_secs(3))
            .send()
            .await
            .map_err(|_| "Could not verify the daemon over the SSH tunnel. Check that the SSH server permits port forwarding and the Amber daemon is running.")?;
        if response.status() != reqwest::StatusCode::UNAUTHORIZED {
            return Err(format!(
                "The SSH tunnel health check returned HTTP {}",
                response.status().as_u16()
            ));
        }
        Ok(())
    }

    pub async fn enroll(&self, code: &str, name: &str) -> Result<String, String> {
        let result = body(
            self.request(Method::POST, "/api/enroll")
                .await?
                .json(&json!({"code":code,"deviceName":name})),
        )
        .await?;
        string(&result, "deviceToken")
    }
    pub async fn session(&self, token: &str) -> Result<String, String> {
        let response = send(
            self.request(Method::POST, "/api/session")
                .await?
                .json(&json!({"deviceToken":token})),
        )
        .await?;
        response
            .headers()
            .get_all(header::SET_COOKIE)
            .iter()
            .filter_map(|h| h.to_str().ok()?.split(';').next())
            .find(|v| {
                (v.starts_with("amber_remote_session=") || v.starts_with("camber_remote_session="))
                    && v.len() > "amber_remote_session=".len()
            })
            .map(str::to_owned)
            .ok_or_else(|| "Session cookie missing".into())
    }
    pub async fn me(&self, cookie: &str) -> Result<Value, String> {
        body(
            self.request(Method::GET, "/api/me")
                .await?
                .header(header::COOKIE, cookie),
        )
        .await
    }
    pub async fn connect(&self, cookie: &str) -> Result<(Socket, Value), String> {
        let (ticket, capability) = self.ws_ticket(cookie).await?;
        let mut url = self.websocket_url("/api/ws", &ticket);
        url.query_pairs_mut()
            .append_pair("conversationProtocol", "2");
        let request = url
            .as_str()
            .into_client_request()
            .map_err(|_| "Invalid WebSocket request")?;
        let config = WebSocketConfig::default()
            .max_message_size(Some(MAX_MESSAGE_BYTES))
            .max_frame_size(Some(MAX_MESSAGE_BYTES));
        Ok((self.upgrade(request, config).await?, capability))
    }

    pub(super) async fn connect_git(
        &self,
        cookie: &str,
        store: &str,
        stream_token: &str,
        proxy: Option<Command>,
    ) -> Result<GitConnection, String> {
        // Authorize the ticket for the actual stream upgrade, including when
        // the daemon was replaced after the prepare RPC.
        let (ticket, capability) = self.ws_ticket(cookie).await?;
        if capability["storeId"] != store {
            return Err("Remote store changed. Open the host to reconnect.".into());
        }
        let url = self.websocket_url(GIT_STREAM_PATH, &ticket);
        let request = git_request(&url, stream_token)?;
        if let Some(proxy) = proxy {
            // Only fall back before presenting the single-use ticket. Once
            // the upgrade starts the remote may already have claimed it.
            if let Ok(Ok((tls, child))) =
                tokio::time::timeout(Duration::from_secs(5), self.git_proxy_tls(proxy)).await
            {
                let (socket, _) = tokio::time::timeout(
                    Duration::from_secs(15),
                    tokio_tungstenite::client_async_with_config(request, tls, Some(git_config())),
                )
                .await
                .map_err(|_| "Git WebSocket connection timed out")?
                .map_err(|_| "Secure Git WebSocket upgrade failed")?;
                return Ok(GitConnection {
                    socket: Either::Right(socket),
                    _proxy: Some(child),
                });
            }
        }
        self.upgrade(request, git_config()).await.map(Into::into)
    }

    async fn git_proxy_tls(&self, mut command: Command) -> Result<(ProxyTls, Child), String> {
        use std::process::Stdio;
        let mut child = command
            .kill_on_drop(true)
            .stdin(Stdio::piped())
            .stdout(Stdio::piped())
            .stderr(Stdio::null())
            .spawn()
            .map_err(|_| "SSH unavailable")?;
        let pipe = tokio::io::join(
            child.stdout.take().expect("piped SSH stdout"),
            child.stdin.take().expect("piped SSH stdin"),
        );
        // Same origin and trust roots as the paired connection. An alias
        // pointing at a different machine must never receive the ticket.
        let host = self.url.host_str().ok_or("Missing Git host")?;
        let tls = tokio_native_tls::TlsConnector::from(self.tls.clone())
            .connect(host, pipe)
            .await
            .map_err(|_| "SSH route could not verify the helper")?;
        Ok((tls, child))
    }

    // Explicit re-enrollment can accept a replacement store, even if the
    // existing device credential still works. Use the authenticated, validated
    // capability, never an ID supplied in setup input.
    pub(super) async fn store_id(&self, cookie: &str) -> Result<String, String> {
        let (_, capability) = self.ws_ticket(cookie).await?;
        string(&capability, "storeId")
    }

    async fn ws_ticket(&self, cookie: &str) -> Result<(String, Value), String> {
        let ticket = body(
            self.request(Method::GET, "/api/ws-ticket")
                .await?
                .header(header::COOKIE, cookie),
        )
        .await?;
        let mut capability = ticket["conversationCapability"].clone();
        capability["rpcNamespace"] = ticket["rpcNamespace"].clone();
        if capability["protocolVersion"] != 2
            || capability["mode"] != "owned"
            || !capability["storeId"].as_str().is_some_and(|id| {
                uuid::Uuid::parse_str(id)
                    .is_ok_and(|uuid| uuid.hyphenated().to_string().eq_ignore_ascii_case(id))
            })
        {
            return Err("Server requires a different conversation protocol".into());
        }
        Ok((string(&ticket, "ticket")?, capability))
    }

    fn websocket_url(&self, path: &str, ticket: &str) -> Url {
        let mut url = self.route(path);
        url.set_scheme("wss").expect("special scheme");
        url.query_pairs_mut().append_pair("ticket", ticket);
        url
    }

    async fn upgrade(
        &self,
        request: Request<()>,
        config: WebSocketConfig,
    ) -> Result<Socket, String> {
        let connector = Some(Connector::NativeTls(self.tls.clone()));
        let address = match &self.tunnel {
            Some(tunnel) => Some(tunnel.address().await?),
            None => None,
        };
        let (ws, _) = tokio::time::timeout(Duration::from_secs(15), async {
            if let Some(address) = address {
                let stream = TcpStream::connect(address).await?;
                stream.set_nodelay(true)?;
                client_async_tls_with_config(request, stream, Some(config), connector).await
            } else {
                connect_async_tls_with_config(request, Some(config), true, connector).await
            }
        })
        .await
        .map_err(|_| "WebSocket connection timed out")?
        .map_err(|_| "Secure WebSocket upgrade failed")?;
        Ok(ws)
    }
}

const GIT_STREAM_PATH: &str = "/api/workspace-git";
pub(super) const GIT_FRAME_LIMIT: usize = 64 << 10;

pub(super) async fn connect_local_git(port: u16, stream_token: &str) -> Result<Socket, String> {
    if port == 0 {
        return Err("Invalid local Git stream port".into());
    }
    let url =
        Url::parse(&format!("ws://127.0.0.1:{port}{GIT_STREAM_PATH}")).expect("IPv4 loopback URL");
    let request = git_request(&url, stream_token)?;
    let (ws, _) = tokio::time::timeout(
        Duration::from_secs(15),
        connect_async_tls_with_config(request, Some(git_config()), true, None),
    )
    .await
    .map_err(|_| "Local Git stream connection timed out")?
    .map_err(|_| "Local Git stream upgrade failed")?;
    Ok(ws)
}

fn git_request(url: &Url, stream_token: &str) -> Result<Request<()>, String> {
    let mut request = url
        .as_str()
        .into_client_request()
        .map_err(|_| "Invalid Git stream request")?;
    let mut header =
        header::HeaderValue::from_str(stream_token).map_err(|_| "Invalid Git stream token")?;
    header.set_sensitive(true);
    request
        .headers_mut()
        .insert("x-camber-stream", header.clone());
    request.headers_mut().insert("x-amber-stream", header);
    Ok(request)
}

fn git_config() -> WebSocketConfig {
    WebSocketConfig::default()
        .max_message_size(Some(GIT_FRAME_LIMIT))
        .max_frame_size(Some(GIT_FRAME_LIMIT))
}
fn string(value: &Value, field: &str) -> Result<String, String> {
    value[field]
        .as_str()
        .filter(|s| !s.is_empty())
        .map(str::to_owned)
        .ok_or_else(|| format!("Server omitted {field}"))
}
async fn send(request: RequestBuilder) -> Result<Response, String> {
    let response = request
        .send()
        .await
        .map_err(|_| "Cannot reach server over verified HTTPS")?;
    if response.status() != reqwest::StatusCode::OK {
        return Err(format!(
            "Server returned HTTP {}",
            response.status().as_u16()
        ));
    }
    Ok(response)
}
async fn body(request: RequestBuilder) -> Result<Value, String> {
    const LIMIT: usize = 64 * 1024;
    let mut response = send(request).await?;
    if response.content_length().is_some_and(|n| n > LIMIT as u64) {
        return Err("Server response too large".into());
    }
    let mut body = Vec::new();
    while let Some(chunk) = response
        .chunk()
        .await
        .map_err(|_| "Invalid server response")?
    {
        if chunk.len() > LIMIT - body.len() {
            return Err("Server response too large".into());
        }
        body.extend_from_slice(&chunk);
    }
    serde_json::from_slice(&body).map_err(|_| "Invalid server response".into())
}

#[cfg(test)]
mod tests {
    use super::*;
    use futures_util::{SinkExt, StreamExt};
    use std::{
        fs,
        io::{BufRead, BufReader},
        process::{Child, Command, Stdio},
    };

    #[test]
    fn origins_never_accept_credentials_paths_or_cleartext() {
        for url in [
            "http://127.0.0.1",
            "https://x:pw@localhost",
            "https://localhost/api",
            "https://localhost/?ticket=test",
            "https://localhost/#token",
        ] {
            assert!(ClientOrigin::new(url, None).is_err(), "{url}");
        }
    }

    struct Peer(Child);
    impl Drop for Peer {
        fn drop(&mut self) {
            let _ = self.0.kill();
            let _ = self.0.wait();
        }
    }

    #[tokio::test]
    async fn enroll_session_and_upgrade_with_profile_ca() {
        verify_client(false).await;
    }

    #[tokio::test]
    async fn enroll_session_and_upgrade_through_tunnel_with_stable_origin() {
        verify_client(true).await;
    }

    async fn verify_client(tunneled: bool) {
        let dir = tempfile::tempdir().unwrap();
        let mut peer = Peer(
            Command::new("python3")
                .arg(concat!(
                    env!("CARGO_MANIFEST_DIR"),
                    "/src/remote/tests/tls_peer.py"
                ))
                .arg(dir.path())
                .arg(if tunneled { "127.0.0.1:18737" } else { "" })
                .stdout(Stdio::piped())
                .spawn()
                .unwrap(),
        );
        let port = BufReader::new(peer.0.stdout.take().unwrap())
            .lines()
            .next()
            .unwrap()
            .unwrap();
        let url = format!("https://127.0.0.1:{port}");
        let ca = fs::read_to_string(dir.path().join("ca.pem")).unwrap();
        let (route, _sender) = Route::ready(format!("127.0.0.1:{port}").parse().unwrap());
        assert!(ClientOrigin::new(&url, None)
            .unwrap()
            .enroll("fixture", "Desktop")
            .await
            .is_err());
        let wrong_host =
            ClientOrigin::new(&format!("https://localhost:{port}"), Some(&ca)).unwrap();
        assert!(wrong_host.session("fake-device").await.is_err());
        let client = if tunneled {
            assert!(ClientOrigin::tunneled(&url, &ca, route.clone()).is_err());
            assert!(ClientOrigin::tunneled(LOOPBACK_ORIGIN, "invalid", route.clone()).is_err());
            let client = ClientOrigin::tunneled(LOOPBACK_ORIGIN, &ca, route).unwrap();
            client.check_unauthenticated().await.unwrap();
            client
        } else {
            assert!(ClientOrigin::new(&url, Some(&ca.repeat(2))).is_err());
            let leaf = fs::read_to_string(dir.path().join("tls.pem")).unwrap();
            assert!(ClientOrigin::new(&url, Some(&leaf)).is_err());
            ClientOrigin::new(&url, Some(&ca)).unwrap()
        };
        assert_eq!(
            client.enroll("oversize", "Desktop").await.unwrap_err(),
            "Server response too large"
        );
        assert_eq!(
            client.enroll("redirect", "Desktop").await.unwrap_err(),
            "Server returned HTTP 307"
        );
        let token = client.enroll("fixture", "Desktop").await.unwrap();
        assert_eq!(
            client.session("invalid").await.unwrap_err(),
            "Server returned HTTP 401"
        );
        let cookie = client.session(&token).await.unwrap();
        assert_eq!(
            client.me(&cookie).await.unwrap()["homeDirectory"],
            "/fixture"
        );
        let enrolled_store = client.store_id(&cookie).await.unwrap();
        let (mut socket, cap) = client.connect(&cookie).await.unwrap();
        assert_eq!(cap["storeId"], enrolled_store);
        assert_eq!(cap["protocolVersion"], 2);
        assert_eq!(
            socket.get_config().max_message_size,
            Some(MAX_MESSAGE_BYTES)
        );
        assert_eq!(socket.get_config().max_frame_size, Some(MAX_MESSAGE_BYTES));
        let frame = socket.next().await.unwrap().unwrap();
        let value: Value = serde_json::from_str(frame.to_text().unwrap()).unwrap();
        assert_eq!(value["method"], "fixture/connected");
        for method in ["amber/workspaceFiles/read", "amber/workspaceFiles/exists"] {
            socket
                .send(tokio_tungstenite::tungstenite::Message::text(
                    json!({"jsonrpc":"2.0","id":1,"method":method}).to_string(),
                ))
                .await
                .unwrap();
            let response = socket.next().await.unwrap().unwrap();
            let data: Value = serde_json::from_str(response.to_text().unwrap()).unwrap();
            if method.ends_with("/read") {
                assert_eq!(data["result"]["content"].as_str().unwrap().len(), 20 << 20);
            } else {
                assert_eq!(data["result"]["exists"], true);
            }
        }
        drop(socket);
        let other_store = "04a38d63-c06b-45dd-af4c-beac227751e6";
        assert_eq!(
            client
                .connect_git(&cookie, other_store, "wrong-stream", None)
                .await
                .unwrap_err(),
            "Remote store changed. Open the host to reconnect."
        );
        let store = cap["storeId"].as_str().unwrap();
        // A failed SSH subprocess must leave the ticket usable on the paired route.
        let failed = tokio::process::Command::new("/usr/bin/false");
        let mut git = client
            .connect_git(&cookie, store, "fixture-stream", Some(failed))
            .await
            .unwrap();
        let Either::Left(socket) = &mut git.socket else {
            panic!("expected fallback")
        };
        assert_eq!(socket.get_config().max_frame_size, Some(GIT_FRAME_LIMIT));
        assert_eq!(
            socket.next().await.unwrap().unwrap().into_data(),
            b"git"[..]
        );
        drop(git);
        if !tunneled {
            let mut proxy = tokio::process::Command::new("sh");
            let script = include_str!("ssh_setup/git-proxy.sh");
            let (_, forward) = script.split_once("# Forward TLS").unwrap();
            proxy.args(["-c", &format!("ip=127.0.0.1; port={port}; {forward}")]);
            let mut git = client
                .connect_git(&cookie, store, "fixture-stream", Some(proxy))
                .await
                .unwrap();
            let Either::Right(socket) = &mut git.socket else {
                panic!("expected SSH route")
            };
            assert_eq!(socket.get_config().max_frame_size, Some(GIT_FRAME_LIMIT));
            assert_eq!(
                socket.next().await.unwrap().unwrap().into_data(),
                b"git"[..]
            );
        }
    }
}
