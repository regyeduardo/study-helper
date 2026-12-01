use std::io::ErrorKind;
use std::net::{TcpListener, TcpStream};
use std::sync::mpsc;
use std::time::Duration;

use tungstenite::handshake::server::{ErrorResponse, Request as Handshake, Response};
use tungstenite::http::StatusCode;
use tungstenite::{accept_hdr, Error, Message};

use crate::capture::{list_microphones, list_sources, os_name, Capture};
use crate::overlay::OverlayHandle;
use crate::protocol::{origin_allowed, OverlayEventKind, Reply, Request};

pub fn serve(listener: TcpListener) {
    for stream in listener.incoming().flatten() {
        std::thread::spawn(move || handle(stream));
    }
}

fn check_origin(request: &Handshake, response: Response) -> Result<Response, ErrorResponse> {
    let origin = request.headers().get("origin").and_then(|value| value.to_str().ok()).unwrap_or("");
    if origin_allowed(origin) {
        return Ok(response);
    }
    let mut refusal = ErrorResponse::new(Some("origin not allowed".into()));
    *refusal.status_mut() = StatusCode::FORBIDDEN;
    Err(refusal)
}

fn reply(socket: &mut tungstenite::WebSocket<TcpStream>, message: &Reply) -> bool {
    let text = serde_json::to_string(message).unwrap_or_default();
    socket.send(Message::text(text)).is_ok()
}

fn handle(stream: TcpStream) {
    let Ok(mut socket) = accept_hdr(stream, check_origin) else { return };
    let _ = socket.get_ref().set_read_timeout(Some(Duration::from_millis(10)));
    let (frames, received) = mpsc::channel::<Vec<u8>>();
    let (ov_tx, ov_rx) = mpsc::channel::<OverlayEventKind>();
    let mut capture: Option<Capture> = None;
    let mut overlay: Option<OverlayHandle> = None;
    let mut overlay_interactive = true;
    let mut overlay_clip = false;

    loop {
        match socket.read() {
            Ok(Message::Text(text)) => {
                let answer = match serde_json::from_str::<Request>(text.as_str()) {
                    Ok(Request::Hello) => Reply::Hello {
                        version: env!("CARGO_PKG_VERSION").into(),
                        os: os_name().into(),
                        capabilities: vec!["audio".into(), "overlay".into()],
                    },
                    Ok(Request::Sources) => {
                        let (listing, windows) = list_sources();
                        Reply::Sources { listing, windows }
                    }
                    Ok(Request::Microphones) => Reply::Microphones { microphones: list_microphones() },
                    Ok(Request::Start { source, microphone }) => {
                        capture = None;
                        while received.try_recv().is_ok() {}
                        match Capture::start(source.clone(), microphone, frames.clone()) {
                            Ok(started) => {
                                capture = Some(started);
                                Reply::Started { source }
                            }
                            Err(message) => Reply::Error { message },
                        }
                    }
                    Ok(Request::Stop) => {
                        capture = None;
                        Reply::Stopped
                    }
                    Ok(Request::OverlayShow { interactive }) => {
                        overlay_interactive = interactive;
                        if let Some(handle) = overlay.as_ref() {
                            handle.set_interactive(interactive);
                            Reply::OverlayState {
                                visible: true,
                                interactive,
                                clip_active: overlay_clip,
                                ops_count: 0,
                                backend: handle.backend.clone(),
                            }
                        } else {
                            match OverlayHandle::open(interactive, ov_tx.clone()) {
                                Ok(handle) => {
                                    let backend = handle.backend.clone();
                                    overlay = Some(handle);
                                    Reply::OverlayState {
                                        visible: true,
                                        interactive,
                                        clip_active: overlay_clip,
                                        ops_count: 0,
                                        backend,
                                    }
                                }
                                Err(message) => Reply::Error { message },
                            }
                        }
                    }
                    Ok(Request::OverlayHide) => {
                        overlay = None;
                        overlay_clip = false;
                        Reply::OverlayState {
                            visible: false,
                            interactive: overlay_interactive,
                            clip_active: false,
                            ops_count: 0,
                            backend: String::new(),
                        }
                    }
                    Ok(Request::OverlayMode { interactive }) => {
                        overlay_interactive = interactive;
                        let backend = overlay.as_ref().map(|h| h.backend.clone()).unwrap_or_default();
                        if let Some(handle) = overlay.as_ref() {
                            handle.set_interactive(interactive);
                        }
                        Reply::OverlayState {
                            visible: overlay.is_some(),
                            interactive,
                            clip_active: overlay_clip,
                            ops_count: 0,
                            backend,
                        }
                    }
                    Ok(Request::OverlayClear) => {
                        let backend = overlay.as_ref().map(|h| h.backend.clone()).unwrap_or_default();
                        if let Some(handle) = overlay.as_ref() {
                            handle.clear();
                        }
                        Reply::OverlayState {
                            visible: overlay.is_some(),
                            interactive: overlay_interactive,
                            clip_active: overlay_clip,
                            ops_count: 0,
                            backend,
                        }
                    }
                    Ok(Request::OverlayClip { active }) => {
                        overlay_clip = active;
                        let backend = overlay.as_ref().map(|h| h.backend.clone()).unwrap_or_default();
                        if let Some(handle) = overlay.as_ref() {
                            handle.set_clip(active);
                        }
                        Reply::OverlayState {
                            visible: overlay.is_some(),
                            interactive: overlay_interactive,
                            clip_active: active,
                            ops_count: 0,
                            backend,
                        }
                    }
                    Err(problem) => Reply::Error { message: problem.to_string() },
                };
                if !reply(&mut socket, &answer) {
                    break;
                }
            }
            Ok(Message::Close(_)) => break,
            Ok(_) => {}
            Err(Error::Io(problem)) if matches!(problem.kind(), ErrorKind::WouldBlock | ErrorKind::TimedOut) => {}
            Err(_) => break,
        }
        while let Ok(frame) = received.try_recv() {
            if capture.is_some() && socket.send(Message::binary(frame)).is_err() {
                return;
            }
        }
        while let Ok(evt) = ov_rx.try_recv() {
            if let OverlayEventKind::State { visible, interactive, clip_active, .. } = &evt {
                overlay_interactive = *interactive;
                overlay_clip = *clip_active;
                if !visible {
                    overlay = None;
                }
            }
            if !reply(&mut socket, &Reply::OverlayEvent { payload: evt }) {
                return;
            }
        }
    }
}
