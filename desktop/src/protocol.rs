use serde::{Deserialize, Serialize};

pub const PORT: u16 = 47811;
pub const SAMPLE_RATE: u32 = 48000;
pub const MICROPHONE: u8 = 0;
pub const SOURCE: u8 = 1;
pub const ALLOWED_ORIGIN: &str = "https://study.ryns.me";

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
#[serde(tag = "kind", rename_all = "lowercase")]
pub enum Source {
    System,
    Window { pid: u32 },
    None,
}

#[derive(Debug, Clone, Copy, PartialEq, Serialize, Deserialize)]
pub struct OverlayPoint {
    pub x: f32,
    pub y: f32,
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
#[serde(tag = "kind", rename_all = "lowercase")]
pub enum OverlayOp {
    Pen { color: String, size: f32, points: Vec<OverlayPoint> },
    Highlight { color: String, size: f32, points: Vec<OverlayPoint> },
    Arrow { color: String, size: f32, from: OverlayPoint, to: OverlayPoint },
    Rect { color: String, size: f32, from: OverlayPoint, to: OverlayPoint },
    Ellipse { color: String, size: f32, from: OverlayPoint, to: OverlayPoint },
    Blur { from: OverlayPoint, to: OverlayPoint },
    Text { color: String, size: f32, at: OverlayPoint, text: String },
    Number { color: String, size: f32, at: OverlayPoint, value: u32 },
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
#[serde(tag = "event", rename_all = "snake_case")]
pub enum OverlayEventKind {
    CaptureImage {
        ops: Vec<OverlayOp>,
        width: u32,
        height: u32,
    },
    ClipStart {
        ops: Vec<OverlayOp>,
        width: u32,
        height: u32,
    },
    ClipEnd {
        ops: Vec<OverlayOp>,
        width: u32,
        height: u32,
    },
    State {
        visible: bool,
        interactive: bool,
        clip_active: bool,
        ops_count: usize,
        backend: String,
    },
}

#[derive(Debug, PartialEq, Deserialize)]
#[serde(tag = "type", rename_all = "snake_case")]
pub enum Request {
    Hello,
    Sources,
    Start {
        source: Source,
        #[serde(default)]
        microphone: Option<String>,
    },
    Microphones,
    Stop,
    OverlayShow {
        #[serde(default = "default_true")]
        interactive: bool,
    },
    OverlayHide,
    OverlayMode {
        interactive: bool,
    },
    OverlayClear,
    OverlayClip {
        active: bool,
    },
}

fn default_true() -> bool {
    true
}

#[derive(Debug, Clone, PartialEq, Serialize)]
pub struct Device {
    pub id: String,
    pub label: String,
}

#[derive(Debug, Clone, PartialEq, Serialize)]
pub struct WindowEntry {
    pub id: String,
    pub title: String,
    pub app: String,
    pub pid: u32,
}

#[derive(Debug, PartialEq, Serialize)]
#[serde(tag = "type", rename_all = "snake_case")]
pub enum Reply {
    Hello {
        version: String,
        os: String,
        capabilities: Vec<String>,
    },
    Sources {
        listing: Listing,
        windows: Vec<WindowEntry>,
    },
    Started {
        source: Source,
    },
    Microphones {
        microphones: Vec<Device>,
    },
    Stopped,
    OverlayState {
        visible: bool,
        interactive: bool,
        clip_active: bool,
        ops_count: usize,
        backend: String,
    },
    OverlayEvent {
        #[serde(flatten)]
        payload: OverlayEventKind,
    },
    Error {
        message: String,
    },
}

#[derive(Debug, Clone, Copy, PartialEq, Serialize)]
#[serde(rename_all = "lowercase")]
pub enum Listing {
    Windows,
    #[cfg_attr(not(target_os = "linux"), allow(dead_code))]
    Programs,
}

pub fn origin_allowed(origin: &str) -> bool {
    if origin == ALLOWED_ORIGIN {
        return true;
    }
    ["http://localhost", "http://127.0.0.1"].iter().any(|base| {
        origin == *base
            || origin
                .strip_prefix(base)
                .and_then(|rest| rest.strip_prefix(':'))
                .is_some_and(|port| !port.is_empty() && port.chars().all(|c| c.is_ascii_digit()))
    })
}

pub fn encode_frame(channel: u8, samples: &[f32]) -> Vec<u8> {
    let mut frame = Vec::with_capacity(1 + samples.len() * 4);
    frame.push(channel);
    for sample in samples {
        frame.extend_from_slice(&sample.to_le_bytes());
    }
    frame
}

#[cfg(any(test, target_os = "linux"))]
pub fn decode_samples(bytes: &[f32_size_guard::Byte]) -> Vec<f32> {
    bytes.chunks_exact(4).map(|chunk| f32::from_le_bytes([chunk[0], chunk[1], chunk[2], chunk[3]])).collect()
}

#[cfg(any(test, target_os = "linux"))]
mod f32_size_guard {
    pub type Byte = u8;
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn accepts_only_the_app_and_local_development() {
        assert!(origin_allowed("https://study.ryns.me"));
        assert!(origin_allowed("http://localhost:5182"));
        assert!(origin_allowed("http://127.0.0.1:5191"));
        assert!(origin_allowed("http://localhost"));
        assert!(!origin_allowed("https://evil.example"));
        assert!(!origin_allowed("http://study.ryns.me"));
        assert!(!origin_allowed("https://study.ryns.me.evil.example"));
        assert!(!origin_allowed("http://localhost.evil.example"));
        assert!(!origin_allowed("http://localhost:"));
        assert!(!origin_allowed("http://localhost:80abc"));
        assert!(!origin_allowed(""));
    }

    #[test]
    fn frames_carry_the_channel_and_little_endian_floats() {
        let frame = encode_frame(SOURCE, &[0.5, -1.0]);
        assert_eq!(frame[0], SOURCE);
        assert_eq!(decode_samples(&frame[1..]), vec![0.5, -1.0]);
    }

    #[test]
    fn reads_the_requests_the_site_sends() {
        assert_eq!(serde_json::from_str::<Request>(r#"{"type":"hello"}"#).unwrap(), Request::Hello);
        assert_eq!(serde_json::from_str::<Request>(r#"{"type":"sources"}"#).unwrap(), Request::Sources);
        assert_eq!(serde_json::from_str::<Request>(r#"{"type":"microphones"}"#).unwrap(), Request::Microphones);
        assert_eq!(
            serde_json::from_str::<Request>(r#"{"type":"start","source":{"kind":"window","pid":42}}"#).unwrap(),
            Request::Start { source: Source::Window { pid: 42 }, microphone: None }
        );
        assert_eq!(
            serde_json::from_str::<Request>(r#"{"type":"overlay_show","interactive":true}"#).unwrap(),
            Request::OverlayShow { interactive: true }
        );
        assert_eq!(serde_json::from_str::<Request>(r#"{"type":"overlay_hide"}"#).unwrap(), Request::OverlayHide);
        assert_eq!(
            serde_json::from_str::<Request>(r#"{"type":"overlay_mode","interactive":false}"#).unwrap(),
            Request::OverlayMode { interactive: false }
        );
        assert_eq!(
            serde_json::from_str::<Request>(r#"{"type":"overlay_clip","active":true}"#).unwrap(),
            Request::OverlayClip { active: true }
        );
    }

    #[test]
    fn writes_the_replies_the_site_reads() {
        let hello = serde_json::to_value(Reply::Hello {
            version: "0.2.0".into(),
            os: "linux".into(),
            capabilities: vec!["audio".into(), "overlay".into()],
        })
        .unwrap();
        assert_eq!(hello["type"], "hello");
        assert_eq!(hello["capabilities"], serde_json::json!(["audio", "overlay"]));

        let evt = serde_json::to_value(Reply::OverlayEvent {
            payload: OverlayEventKind::CaptureImage {
                ops: vec![OverlayOp::Number {
                    color: "#ef4444".into(),
                    size: 6.0,
                    at: OverlayPoint { x: 100.0, y: 80.0 },
                    value: 1,
                }],
                width: 1920,
                height: 1080,
            },
        })
        .unwrap();
        assert_eq!(evt["type"], "overlay_event");
        assert_eq!(evt["event"], "capture_image");
        assert_eq!(evt["width"], 1920);
    }
}
