//! Native clients never follow redirects. Credentials and the optional trust
//! anchor belong to a single immutable origin for the lifetime of a window.
use native_tls::TlsConnector;
use reqwest::{header, Client, RequestBuilder, Response, Url};
use serde_json::{json, Value};
use std::time::Duration;
use tokio::net::TcpStream;
use tokio_tungstenite::{
    connect_async_tls_with_config, Connector, MaybeTlsStream, WebSocketStream,
};

// workspacefiles.MaxFileBytes of text can expand to six JSON bytes per input
// byte. Match the helper's socket allowance for the path and RPC envelope.
const MAX_MESSAGE_BYTES: usize = 6 * (20 << 20) + (64 << 10);

pub(super) type Socket = WebSocketStream<MaybeTlsStream<TcpStream>>;
pub(super) struct ClientOrigin {
    url: Url,
    http: Client,
    tls: TlsConnector,
}
impl ClientOrigin {
    pub fn new(address: &str, ca: Option<&str>) -> Result<Self, String> {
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
        })
    }
    fn route(&self, path: &str) -> Url {
        let mut url = self.url.clone();
        url.set_path(path);
        url
    }
    pub async fn enroll(&self, code: &str, name: &str) -> Result<String, String> {
        let result = body(
            self.http
                .post(self.route("/api/enroll"))
                .json(&json!({"code":code,"deviceName":name})),
        )
        .await?;
        string(&result, "deviceToken")
    }
    pub async fn session(&self, token: &str) -> Result<String, String> {
        let response = send(
            self.http
                .post(self.route("/api/session"))
                .json(&json!({"deviceToken":token})),
        )
        .await?;
        response
            .headers()
            .get_all(header::SET_COOKIE)
            .iter()
            .filter_map(|h| h.to_str().ok()?.split(';').next())
            .find(|v| {
                v.starts_with("camber_remote_session=") && v.len() > "camber_remote_session=".len()
            })
            .map(str::to_owned)
            .ok_or_else(|| "Session cookie missing".into())
    }
    pub async fn me(&self, cookie: &str) -> Result<Value, String> {
        body(
            self.http
                .get(self.route("/api/me"))
                .header(header::COOKIE, cookie),
        )
        .await
    }
    pub async fn connect(&self, cookie: &str) -> Result<(Socket, Value), String> {
        let ticket = body(
            self.http
                .get(self.route("/api/ws-ticket"))
                .header(header::COOKIE, cookie),
        )
        .await?;
        let capability = ticket["conversationCapability"].clone();
        if capability["protocolVersion"] != 2
            || capability["mode"] != "owned"
            || !capability["storeId"].as_str().is_some_and(|id| {
                uuid::Uuid::parse_str(id)
                    .is_ok_and(|uuid| uuid.hyphenated().to_string().eq_ignore_ascii_case(id))
            })
        {
            return Err("Server requires a different conversation protocol".into());
        }
        let mut url = self.route("/api/ws");
        url.set_scheme("wss").expect("special scheme");
        url.query_pairs_mut()
            .append_pair("ticket", &string(&ticket, "ticket")?)
            .append_pair("conversationProtocol", "2");
        let (ws, _) = tokio::time::timeout(
            Duration::from_secs(15),
            connect_async_tls_with_config(
                url.as_str(),
                Some(
                    tokio_tungstenite::tungstenite::protocol::WebSocketConfig::default()
                        .max_message_size(Some(MAX_MESSAGE_BYTES))
                        .max_frame_size(Some(MAX_MESSAGE_BYTES)),
                ),
                true,
                Some(Connector::NativeTls(self.tls.clone())),
            ),
        )
        .await
        .map_err(|_| "WebSocket connection timed out")?
        .map_err(|_| "Secure WebSocket upgrade failed")?;
        Ok((ws, capability))
    }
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
        let dir = tempfile::tempdir().unwrap();
        let mut peer = Peer(
            Command::new("python3")
                .arg(concat!(
                    env!("CARGO_MANIFEST_DIR"),
                    "/src/remote/tests/tls_peer.py"
                ))
                .arg(dir.path())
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
        assert!(ClientOrigin::new(&url, Some(&ca.repeat(2))).is_err());
        let leaf = fs::read_to_string(dir.path().join("tls.pem")).unwrap();
        assert!(ClientOrigin::new(&url, Some(&leaf)).is_err());
        let client = ClientOrigin::new(&url, Some(&ca)).unwrap();
        assert_eq!(
            client.enroll("oversize", "Desktop").await.unwrap_err(),
            "Server response too large"
        );
        assert!(ClientOrigin::new(&url, None)
            .unwrap()
            .enroll("fixture", "Desktop")
            .await
            .is_err());
        let wrong_host =
            ClientOrigin::new(&format!("https://localhost:{port}"), Some(&ca)).unwrap();
        assert!(wrong_host.session("fake-device").await.is_err());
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
        let (mut socket, cap) = client.connect(&cookie).await.unwrap();
        assert_eq!(cap["protocolVersion"], 2);
        assert_eq!(
            socket.get_config().max_message_size,
            Some(MAX_MESSAGE_BYTES)
        );
        assert_eq!(socket.get_config().max_frame_size, Some(MAX_MESSAGE_BYTES));
        let frame = socket.next().await.unwrap().unwrap();
        let value: Value = serde_json::from_str(frame.to_text().unwrap()).unwrap();
        assert_eq!(value["method"], "fixture/connected");
        for method in ["camber/workspaceFiles/read", "camber/workspaceFiles/exists"] {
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
    }
}
