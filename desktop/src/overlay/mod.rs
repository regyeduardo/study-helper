pub mod render;

#[cfg(target_os = "linux")]
mod linux_wayland;
#[cfg(target_os = "linux")]
mod linux_x11;
#[cfg(windows)]
mod windows;

use std::sync::mpsc::{self, Receiver, Sender};
use std::thread::JoinHandle;

use crate::protocol::{OverlayEventKind, OverlayOp, OverlayPoint};

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Tool {
    Rect,
    Arrow,
    Ellipse,
    Pen,
    Highlight,
    Text,
    Number,
    Blur,
}

pub const PALETTE: [(&str, u32); 6] = [
    ("#ef4444", 0xFFFF_3B30), // Vermelho
    ("#f59e0b", 0xFFFF_B020), // Amarelo
    ("#22c55e", 0xFF22_C55E), // Verde
    ("#3b82f6", 0xFF3B_82F6), // Azul
    ("#ffffff", 0xFFFF_FFFF), // Branco
    ("#111827", 0xFF11_1827), // Preto
];

pub const SIZES: [f32; 3] = [3.0, 6.0, 10.0];

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum ToolbarAction {
    ToggleInteractive,
    SelectTool(Tool),
    SelectColor(usize),
    SelectSize(usize),
    Undo,
    Clear,
    CaptureImage,
    ToggleClip,
    Hide,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct HitRect {
    pub x: i32,
    pub y: i32,
    pub w: i32,
    pub h: i32,
    pub action: ToolbarAction,
}

impl HitRect {
    pub fn contains(&self, px: i32, py: i32) -> bool {
        px >= self.x && px < self.x + self.w && py >= self.y && py < self.y + self.h
    }
}

#[derive(Debug, Clone)]
pub struct TextDraft {
    pub at: OverlayPoint,
    pub text: String,
}

#[derive(Debug, Clone)]
pub struct OverlayState {
    pub width: u32,
    pub height: u32,
    pub visible: bool,
    pub interactive: bool,
    pub clip_active: bool,
    pub tool: Tool,
    pub color_idx: usize,
    pub size_idx: usize,
    pub ops: Vec<OverlayOp>,
    pub undone: Vec<OverlayOp>,
    pub draft: Option<OverlayOp>,
    pub text_draft: Option<TextDraft>,
    pub toolbar_bounds: (i32, i32, i32, i32),
    pub buttons: Vec<HitRect>,
}

impl OverlayState {
    pub fn new(width: u32, height: u32, interactive: bool) -> Self {
        let mut state = Self {
            width: width.max(320),
            height: height.max(240),
            visible: true,
            interactive,
            clip_active: false,
            tool: Tool::Rect,
            color_idx: 0,
            size_idx: 1,
            ops: Vec::new(),
            undone: Vec::new(),
            draft: None,
            text_draft: None,
            toolbar_bounds: (0, 0, 0, 0),
            buttons: Vec::new(),
        };
        state.rebuild_layout();
        state
    }

    pub fn color_hex(&self) -> &'static str {
        PALETTE[self.color_idx % PALETTE.len()].0
    }

    pub fn stroke_size(&self) -> f32 {
        SIZES[self.size_idx % SIZES.len()]
    }

    pub fn next_number(&self) -> u32 {
        self.ops
            .iter()
            .filter_map(|op| match op {
                OverlayOp::Number { value, .. } => Some(*value),
                _ => None,
            })
            .max()
            .unwrap_or(0)
            + 1
    }

    pub fn rebuild_layout(&mut self) {
        self.buttons.clear();
        let w = self.width as i32;
        if !self.interactive {
            // Compact discrete floating pill at top-center for click-through mode
            let pill_w = if self.clip_active { 316 } else { 228 };
            let pill_h = 38;
            let x = ((w - pill_w) / 2).max(12);
            let y = 14;
            self.toolbar_bounds = (x, y, pill_w, pill_h);
            self.buttons.push(HitRect { x: x + 6, y: y + 5, w: 96, h: 28, action: ToolbarAction::ToggleInteractive });
            self.buttons.push(HitRect { x: x + 108, y: y + 5, w: 72, h: 28, action: ToolbarAction::CaptureImage });
            if self.clip_active {
                self.buttons.push(HitRect { x: x + 186, y: y + 5, w: 88, h: 28, action: ToolbarAction::ToggleClip });
                self.buttons.push(HitRect { x: x + 280, y: y + 5, w: 30, h: 28, action: ToolbarAction::Hide });
            } else {
                self.buttons.push(HitRect { x: x + 186, y: y + 5, w: 34, h: 28, action: ToolbarAction::Hide });
            }
            return;
        }

        // Tier 1 + Tier 2 Flameshot-style progressive floating toolbar (top-center)
        let bar_w = 720.min(w - 24);
        let bar_h = 76;
        let bx = ((w - bar_w) / 2).max(12);
        let by = 14;
        self.toolbar_bounds = (bx, by, bar_w, bar_h);

        let mut cx = bx + 8;
        let row1_y = by + 6;
        let h1 = 28;
        // Mode switch (Pass-through)
        self.buttons.push(HitRect { x: cx, y: row1_y, w: 76, h: h1, action: ToolbarAction::ToggleInteractive });
        cx += 82;

        // 8 Flameshot tools
        let tools = [
            Tool::Rect,
            Tool::Arrow,
            Tool::Ellipse,
            Tool::Pen,
            Tool::Highlight,
            Tool::Text,
            Tool::Number,
            Tool::Blur,
        ];
        for tool in tools {
            self.buttons.push(HitRect { x: cx, y: row1_y, w: 34, h: h1, action: ToolbarAction::SelectTool(tool) });
            cx += 38;
        }
        cx += 6;
        // Undo & Clear
        self.buttons.push(HitRect { x: cx, y: row1_y, w: 34, h: h1, action: ToolbarAction::Undo });
        cx += 38;
        self.buttons.push(HitRect { x: cx, y: row1_y, w: 34, h: h1, action: ToolbarAction::Clear });
        cx += 44;

        // Primary capture actions: Print + Trecho + Hide
        self.buttons.push(HitRect { x: cx, y: row1_y, w: 74, h: h1, action: ToolbarAction::CaptureImage });
        cx += 80;
        self.buttons.push(HitRect { x: cx, y: row1_y, w: 92, h: h1, action: ToolbarAction::ToggleClip });
        cx += 98;
        self.buttons.push(HitRect { x: (bx + bar_w - 36).max(cx), y: row1_y, w: 28, h: h1, action: ToolbarAction::Hide });

        // Row 2: Color palette swatches + Stroke thickness
        let row2_y = by + 42;
        let mut c2 = bx + 12;
        for idx in 0..PALETTE.len() {
            self.buttons.push(HitRect { x: c2, y: row2_y + 2, w: 22, h: 22, action: ToolbarAction::SelectColor(idx) });
            c2 += 28;
        }
        c2 += 16;
        for idx in 0..SIZES.len() {
            self.buttons.push(HitRect { x: c2, y: row2_y, w: 54, h: 26, action: ToolbarAction::SelectSize(idx) });
            c2 += 58;
        }
    }

    pub fn commit_text(&mut self) {
        if let Some(draft) = self.text_draft.take() {
            let trimmed = draft.text.trim().to_string();
            if !trimmed.is_empty() {
                self.ops.push(OverlayOp::Text {
                    color: self.color_hex().into(),
                    size: self.stroke_size(),
                    at: draft.at,
                    text: trimmed,
                });
                self.undone.clear();
            }
        }
    }

    pub fn undo(&mut self) {
        if let Some(last) = self.ops.pop() {
            self.undone.push(last);
        }
    }

    pub fn redo(&mut self) {
        if let Some(op) = self.undone.pop() {
            self.ops.push(op);
        }
    }

    pub fn clear(&mut self) {
        self.ops.clear();
        self.undone.clear();
        self.draft = None;
        self.text_draft = None;
    }

    pub fn adjust_size(&mut self, delta: i32) {
        let next = (self.size_idx as i32 + delta).clamp(0, (SIZES.len() - 1) as i32) as usize;
        self.size_idx = next;
    }

    pub fn on_pointer_down(&mut self, x: f32, y: f32, backend: &str) -> Vec<OverlayEventKind> {
        let (ix, iy) = (x as i32, y as i32);
        if let Some(btn) = self.buttons.iter().find(|btn| btn.contains(ix, iy)).copied() {
            return self.apply_toolbar(btn.action, backend);
        }
        // Click inside toolbar chrome shouldn't start a drawing stroke
        let (bx, by, bw, bh) = self.toolbar_bounds;
        if ix >= bx && ix < bx + bw && iy >= by && iy < by + bh {
            return Vec::new();
        }
        if !self.interactive {
            return Vec::new();
        }

        self.commit_text();
        let pt = OverlayPoint { x, y };
        match self.tool {
            Tool::Text => {
                self.text_draft = Some(TextDraft { at: pt, text: String::new() });
            }
            Tool::Number => {
                let value = self.next_number();
                self.ops.push(OverlayOp::Number {
                    color: self.color_hex().into(),
                    size: self.stroke_size(),
                    at: pt,
                    value,
                });
                self.undone.clear();
            }
            Tool::Pen => {
                self.draft = Some(OverlayOp::Pen { color: self.color_hex().into(), size: self.stroke_size(), points: vec![pt] });
            }
            Tool::Highlight => {
                self.draft = Some(OverlayOp::Highlight { color: self.color_hex().into(), size: self.stroke_size(), points: vec![pt] });
            }
            Tool::Arrow => {
                self.draft = Some(OverlayOp::Arrow { color: self.color_hex().into(), size: self.stroke_size(), from: pt, to: pt });
            }
            Tool::Rect => {
                self.draft = Some(OverlayOp::Rect { color: self.color_hex().into(), size: self.stroke_size(), from: pt, to: pt });
            }
            Tool::Ellipse => {
                self.draft = Some(OverlayOp::Ellipse { color: self.color_hex().into(), size: self.stroke_size(), from: pt, to: pt });
            }
            Tool::Blur => {
                self.draft = Some(OverlayOp::Blur { from: pt, to: pt });
            }
        }
        Vec::new()
    }

    pub fn on_pointer_move(&mut self, x: f32, y: f32) -> bool {
        let Some(draft) = self.draft.as_mut() else { return false };
        let pt = OverlayPoint { x, y };
        match draft {
            OverlayOp::Pen { points, .. } | OverlayOp::Highlight { points, .. } => {
                points.push(pt);
            }
            OverlayOp::Arrow { to, .. } | OverlayOp::Rect { to, .. } | OverlayOp::Ellipse { to, .. } | OverlayOp::Blur { to, .. } => {
                *to = pt;
            }
            OverlayOp::Text { .. } | OverlayOp::Number { .. } => return false,
        }
        true
    }

    pub fn on_pointer_up(&mut self, backend: &str) -> Vec<OverlayEventKind> {
        let Some(finished) = self.draft.take() else { return Vec::new() };
        self.ops.push(finished);
        self.undone.clear();
        vec![self.state_event(backend)]
    }

    pub fn on_key_char(&mut self, ch: char, ctrl: bool, backend: &str) -> Vec<OverlayEventKind> {
        if self.text_draft.is_some() {
            match ch {
                '\r' | '\n' => {
                    self.commit_text();
                    return vec![self.state_event(backend)];
                }
                '\u{8}' | '\u{7f}' => {
                    if let Some(draft) = self.text_draft.as_mut() {
                        draft.text.pop();
                    }
                    return Vec::new();
                }
                '\u{1b}' => {
                    self.text_draft = None;
                    return Vec::new();
                }
                c if !c.is_control() => {
                    if let Some(draft) = self.text_draft.as_mut() {
                        if draft.text.chars().count() < 120 {
                            draft.text.push(c);
                        }
                    }
                    return Vec::new();
                }
                _ => return Vec::new(),
            }
        }

        if ch == '\u{1b}' {
            // Escape drops to click-through pass-through (or hides if already in pass-through)
            if self.interactive {
                self.interactive = false;
                self.rebuild_layout();
                return vec![self.state_event(backend)];
            }
            self.visible = false;
            return vec![self.state_event(backend)];
        }

        let lower = ch.to_ascii_lowercase();
        if ctrl {
            if lower == 'z' {
                self.undo();
                return vec![self.state_event(backend)];
            }
            if lower == 'y' {
                self.redo();
                return vec![self.state_event(backend)];
            }
            return Vec::new();
        }

        match lower {
            'r' => self.tool = Tool::Rect,
            'a' => self.tool = Tool::Arrow,
            'e' => self.tool = Tool::Ellipse,
            'p' => self.tool = Tool::Pen,
            'h' => self.tool = Tool::Highlight,
            't' => self.tool = Tool::Text,
            'n' => self.tool = Tool::Number,
            'b' => self.tool = Tool::Blur,
            _ => {}
        }
        Vec::new()
    }

    pub fn apply_toolbar(&mut self, action: ToolbarAction, backend: &str) -> Vec<OverlayEventKind> {
        match action {
            ToolbarAction::ToggleInteractive => {
                self.commit_text();
                self.interactive = !self.interactive;
                self.rebuild_layout();
                vec![self.state_event(backend)]
            }
            ToolbarAction::SelectTool(tool) => {
                self.commit_text();
                self.tool = tool;
                Vec::new()
            }
            ToolbarAction::SelectColor(idx) => {
                self.color_idx = idx % PALETTE.len();
                Vec::new()
            }
            ToolbarAction::SelectSize(idx) => {
                self.size_idx = idx % SIZES.len();
                Vec::new()
            }
            ToolbarAction::Undo => {
                self.undo();
                vec![self.state_event(backend)]
            }
            ToolbarAction::Clear => {
                self.clear();
                vec![self.state_event(backend)]
            }
            ToolbarAction::CaptureImage => {
                self.commit_text();
                vec![OverlayEventKind::CaptureImage {
                    ops: self.ops.clone(),
                    width: self.width,
                    height: self.height,
                }]
            }
            ToolbarAction::ToggleClip => {
                self.commit_text();
                self.clip_active = !self.clip_active;
                self.rebuild_layout();
                let evt = if self.clip_active {
                    OverlayEventKind::ClipStart {
                        ops: self.ops.clone(),
                        width: self.width,
                        height: self.height,
                    }
                } else {
                    OverlayEventKind::ClipEnd {
                        ops: self.ops.clone(),
                        width: self.width,
                        height: self.height,
                    }
                };
                vec![evt, self.state_event(backend)]
            }
            ToolbarAction::Hide => {
                self.commit_text();
                self.visible = false;
                vec![self.state_event(backend)]
            }
        }
    }

    pub fn state_event(&self, backend: &str) -> OverlayEventKind {
        OverlayEventKind::State {
            visible: self.visible,
            interactive: self.interactive,
            clip_active: self.clip_active,
            ops_count: self.ops.len(),
            backend: backend.into(),
        }
    }
}

pub enum OverlayCommand {
    SetInteractive(bool),
    Clear,
    SetClip(bool),
    Close,
}

pub struct OverlayHandle {
    commands: Sender<OverlayCommand>,
    thread: Option<JoinHandle<()>>,
    pub backend: String,
}

impl OverlayHandle {
    pub fn open(interactive: bool, events: Sender<OverlayEventKind>) -> Result<Self, String> {
        let (commands, rx) = mpsc::channel::<OverlayCommand>();
        let (ready_tx, ready_rx) = mpsc::channel::<Result<String, String>>();
        let thread = std::thread::spawn(move || run_platform(interactive, rx, events, ready_tx));
        match ready_rx.recv_timeout(std::time::Duration::from_secs(5)) {
            Ok(Ok(backend)) => Ok(Self { commands, thread: Some(thread), backend }),
            Ok(Err(message)) => {
                let _ = thread.join();
                Err(message)
            }
            Err(_) => {
                let _ = commands.send(OverlayCommand::Close);
                let _ = thread.join();
                Err("A suíte de marcação não respondeu ao abrir.".into())
            }
        }
    }

    pub fn set_interactive(&self, interactive: bool) {
        let _ = self.commands.send(OverlayCommand::SetInteractive(interactive));
    }

    pub fn clear(&self) {
        let _ = self.commands.send(OverlayCommand::Clear);
    }

    pub fn set_clip(&self, active: bool) {
        let _ = self.commands.send(OverlayCommand::SetClip(active));
    }
}

impl Drop for OverlayHandle {
    fn drop(&mut self) {
        let _ = self.commands.send(OverlayCommand::Close);
        if let Some(thread) = self.thread.take() {
            let _ = thread.join();
        }
    }
}

#[cfg(target_os = "linux")]
fn run_platform(
    interactive: bool,
    commands: Receiver<OverlayCommand>,
    events: Sender<OverlayEventKind>,
    ready: Sender<Result<String, String>>,
) {
    // Prefer native Wayland layer-shell when running in a Wayland session with wlr-layer-shell;
    // transparently fall back to X11/XWayland when under X11 or GNOME Wayland.
    if std::env::var_os("WAYLAND_DISPLAY").is_some() {
        match linux_wayland::try_open(interactive, &commands, &events) {
            Ok(()) => {
                let _ = ready.send(Ok("wayland-layer-shell".into()));
                return;
            }
            Err(linux_wayland::WaylandFallback::FallbackToX11) => {}
            Err(linux_wayland::WaylandFallback::StartedAndDone) => return,
            Err(linux_wayland::WaylandFallback::Fatal(err)) => {
                let _ = ready.send(Err(err));
                return;
            }
        }
    }
    linux_x11::run(interactive, commands, events, ready);
}

#[cfg(windows)]
fn run_platform(
    interactive: bool,
    commands: Receiver<OverlayCommand>,
    events: Sender<OverlayEventKind>,
    ready: Sender<Result<String, String>>,
) {
    windows::run(interactive, commands, events, ready);
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn draws_shapes_undoes_and_emits_capture_and_clip_events() {
        let mut state = OverlayState::new(1920, 1080, true);
        // Draw a rectangle below the toolbar
        state.on_pointer_down(200.0, 200.0, "test");
        assert!(state.on_pointer_move(420.0, 360.0));
        let evs = state.on_pointer_up("test");
        assert_eq!(state.ops.len(), 1);
        assert!(matches!(evs.first(), Some(OverlayEventKind::State { ops_count: 1, .. })));

        // Switch to Number tool via hotkey and drop two numbered callouts
        state.on_key_char('n', false, "test");
        assert_eq!(state.tool, Tool::Number);
        state.on_pointer_down(500.0, 400.0, "test");
        state.on_pointer_down(600.0, 450.0, "test");
        assert_eq!(state.ops.len(), 3);
        assert_eq!(state.next_number(), 3);

        // Undo / Redo
        state.on_key_char('z', true, "test");
        assert_eq!(state.ops.len(), 2);
        state.on_key_char('y', true, "test");
        assert_eq!(state.ops.len(), 3);

        // Trigger static print capture
        let print_events = state.apply_toolbar(ToolbarAction::CaptureImage, "test");
        assert!(matches!(print_events.as_slice(), [OverlayEventKind::CaptureImage { ops, width: 1920, height: 1080 }] if ops.len() == 3));

        // Start & finish a video clip mark
        let start_events = state.apply_toolbar(ToolbarAction::ToggleClip, "test");
        assert!(state.clip_active);
        assert!(matches!(start_events.first(), Some(OverlayEventKind::ClipStart { .. })));

        let end_events = state.apply_toolbar(ToolbarAction::ToggleClip, "test");
        assert!(!state.clip_active);
        assert!(matches!(end_events.first(), Some(OverlayEventKind::ClipEnd { .. })));
    }

    #[test]
    fn toggles_between_interactive_and_passthrough_click_through_mode() {
        let mut state = OverlayState::new(1280, 720, true);
        assert!(state.interactive);
        // Clicking outside toolbar in pass-through mode does not draw
        state.apply_toolbar(ToolbarAction::ToggleInteractive, "test");
        assert!(!state.interactive);
        state.on_pointer_down(500.0, 500.0, "test");
        assert!(state.ops.is_empty());
        assert!(state.draft.is_none());
    }

    #[test]
    fn text_tool_captures_typing_and_commits_on_enter() {
        let mut state = OverlayState::new(1280, 720, true);
        state.on_key_char('t', false, "test");
        state.on_pointer_down(300.0, 300.0, "test");
        assert!(state.text_draft.is_some());
        for ch in "Detalhe X".chars() {
            state.on_key_char(ch, false, "test");
        }
        state.on_key_char('\n', false, "test");
        assert!(state.text_draft.is_none());
        assert_eq!(state.ops.len(), 1);
        assert!(matches!(&state.ops[0], OverlayOp::Text { text, .. } if text == "Detalhe X"));
    }
}
