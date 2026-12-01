//! Pure-Rust premultiplied ARGB32 software rasterizer for the native transparent overlay.
//! Shared identically by Linux X11, Linux Wayland, and Windows Win32 (`UpdateLayeredWindow`).

use crate::overlay::{OverlayState, Tool, ToolbarAction, PALETTE};
use crate::protocol::{OverlayOp, OverlayPoint};

pub fn parse_hex_argb(hex: &str, alpha: u8) -> u32 {
    let trimmed = hex.trim_start_matches('#');
    if trimmed.len() == 6 {
        if let Ok(rgb) = u32::from_str_radix(trimmed, 16) {
            return ((alpha as u32) << 24) | rgb;
        }
    }
    ((alpha as u32) << 24) | 0x00EF_4444
}

/// Premultiply straight ARGB into BGRA/ARGB u32 in native little-endian (0xAARRGGBB).
#[inline]
fn premul(argb: u32) -> u32 {
    let a = (argb >> 24) & 0xFF;
    let r = (((argb >> 16) & 0xFF) * a + 127) / 255;
    let g = (((argb >> 8) & 0xFF) * a + 127) / 255;
    let b = ((argb & 0xFF) * a + 127) / 255;
    (a << 24) | (r << 16) | (g << 8) | b
}

/// Alpha-over blend of premultiplied src onto premultiplied dst (0xAARRGGBB).
#[inline]
fn blend_over(dst: u32, src_straight: u32) -> u32 {
    let sa = (src_straight >> 24) & 0xFF;
    if sa == 0 {
        return dst;
    }
    if sa == 255 {
        return src_straight;
    }
    let src = premul(src_straight);
    let inv = 255 - sa;
    let da = (dst >> 24) & 0xFF;
    let dr = (dst >> 16) & 0xFF;
    let dg = (dst >> 8) & 0xFF;
    let db = dst & 0xFF;

    let sr = (src >> 16) & 0xFF;
    let sg = (src >> 8) & 0xFF;
    let sb = src & 0xFF;

    let oa = (sa + (da * inv + 127) / 255).min(255);
    let or = (sr + (dr * inv + 127) / 255).min(255);
    let og = (sg + (dg * inv + 127) / 255).min(255);
    let ob = (sb + (db * inv + 127) / 255).min(255);
    (oa << 24) | (or << 16) | (og << 8) | ob
}

struct Canvas<'a> {
    buf: &'a mut [u32],
    w: i32,
    h: i32,
}

impl<'a> Canvas<'a> {
    #[inline]
    fn put(&mut self, x: i32, y: i32, argb: u32) {
        if x < 0 || y < 0 || x >= self.w || y >= self.h {
            return;
        }
        let idx = (y * self.w + x) as usize;
        self.buf[idx] = blend_over(self.buf[idx], argb);
    }

    fn fill_rect(&mut self, x: i32, y: i32, w: i32, h: i32, argb: u32) {
        let x0 = x.max(0);
        let y0 = y.max(0);
        let x1 = (x + w).min(self.w);
        let y1 = (y + h).min(self.h);
        for py in y0..y1 {
            let row = (py * self.w) as usize;
            for px in x0..x1 {
                self.buf[row + px as usize] = blend_over(self.buf[row + px as usize], argb);
            }
        }
    }

    fn fill_rounded_rect(&mut self, x: i32, y: i32, w: i32, h: i32, radius: i32, argb: u32) {
        let r = radius.min(w / 2).min(h / 2).max(0);
        let x0 = x.max(0);
        let y0 = y.max(0);
        let x1 = (x + w).min(self.w);
        let y1 = (y + h).min(self.h);
        for py in y0..y1 {
            for px in x0..x1 {
                let dx = if px < x + r {
                    (x + r) - px
                } else if px >= x + w - r {
                    px - (x + w - r - 1)
                } else {
                    0
                };
                let dy = if py < y + r {
                    (y + r) - py
                } else if py >= y + h - r {
                    py - (y + h - r - 1)
                } else {
                    0
                };
                if dx * dx + dy * dy <= r * r {
                    self.put(px, py, argb);
                }
            }
        }
    }

    fn stroke_rect(&mut self, x: i32, y: i32, w: i32, h: i32, thickness: i32, argb: u32) {
        let t = thickness.max(1);
        self.fill_rect(x, y, w, t, argb);
        self.fill_rect(x, y + h - t, w, t, argb);
        self.fill_rect(x, y + t, t, (h - 2 * t).max(0), argb);
        self.fill_rect(x + w - t, y + t, t, (h - 2 * t).max(0), argb);
    }

    fn fill_circle(&mut self, cx: i32, cy: i32, r: i32, argb: u32) {
        let r2 = r * r;
        let x0 = (cx - r).max(0);
        let x1 = (cx + r).min(self.w - 1);
        let y0 = (cy - r).max(0);
        let y1 = (cy + r).min(self.h - 1);
        for py in y0..=y1 {
            let dy = py - cy;
            for px in x0..=x1 {
                let dx = px - cx;
                if dx * dx + dy * dy <= r2 {
                    self.put(px, py, argb);
                }
            }
        }
    }

    fn draw_line(&mut self, from: OverlayPoint, to: OverlayPoint, thickness: f32, argb: u32) {
        let dx = to.x - from.x;
        let dy = to.y - from.y;
        let steps = dx.abs().max(dy.abs()).ceil().max(1.0) as i32;
        let r = (thickness * 0.5).round().max(1.0) as i32;
        for i in 0..=steps {
            let t = i as f32 / steps as f32;
            let px = (from.x + dx * t).round() as i32;
            let py = (from.y + dy * t).round() as i32;
            self.fill_circle(px, py, r, argb);
        }
    }

    fn fill_triangle(&mut self, p0: OverlayPoint, p1: OverlayPoint, p2: OverlayPoint, argb: u32) {
        let min_x = p0.x.min(p1.x).min(p2.x).floor() as i32;
        let max_x = p0.x.max(p1.x).max(p2.x).ceil() as i32;
        let min_y = p0.y.min(p1.y).min(p2.y).floor() as i32;
        let max_y = p0.y.max(p1.y).max(p2.y).ceil() as i32;
        let edge = |a: OverlayPoint, b: OverlayPoint, c: OverlayPoint| (c.x - a.x) * (b.y - a.y) - (c.y - a.y) * (b.x - a.x);
        let area = edge(p0, p1, p2);
        if area.abs() < 0.001 {
            return;
        }
        for py in min_y.max(0)..=max_y.min(self.h - 1) {
            for px in min_x.max(0)..=max_x.min(self.w - 1) {
                let p = OverlayPoint { x: px as f32 + 0.5, y: py as f32 + 0.5 };
                let w0 = edge(p1, p2, p);
                let w1 = edge(p2, p0, p);
                let w2 = edge(p0, p1, p);
                if (area > 0.0 && w0 >= 0.0 && w1 >= 0.0 && w2 >= 0.0) || (area < 0.0 && w0 <= 0.0 && w1 <= 0.0 && w2 <= 0.0) {
                    self.put(px, py, argb);
                }
            }
        }
    }

    fn stroke_ellipse(&mut self, from: OverlayPoint, to: OverlayPoint, thickness: f32, argb: u32) {
        let cx = (from.x + to.x) * 0.5;
        let cy = (from.y + to.y) * 0.5;
        let rx = (to.x - from.x).abs() * 0.5;
        let ry = (to.y - from.y).abs() * 0.5;
        if rx < 2.0 || ry < 2.0 {
            return;
        }
        let steps = ((rx + ry) * 2.2).clamp(32.0, 360.0) as i32;
        let r = (thickness * 0.5).round().max(1.0) as i32;
        for i in 0..steps {
            let a = (i as f32 / steps as f32) * std::f32::consts::TAU;
            let px = (cx + rx * a.cos()).round() as i32;
            let py = (cy + ry * a.sin()).round() as i32;
            self.fill_circle(px, py, r, argb);
        }
    }

    fn draw_text(&mut self, x: i32, y: i32, text: &str, scale: i32, argb: u32) {
        let s = scale.max(1);
        let mut cx = x;
        for ch in text.chars() {
            let glyph = glyph_5x7(ch);
            for (row, bits) in glyph.iter().enumerate() {
                for col in 0..5 {
                    if (bits >> (4 - col)) & 1 == 1 {
                        self.fill_rect(cx + col * s, y + row as i32 * s, s, s, argb);
                    }
                }
            }
            cx += 6 * s;
        }
    }

    fn draw_op(&mut self, op: &OverlayOp) {
        match op {
            OverlayOp::Pen { color, size, points } => {
                let c = parse_hex_argb(color, 255);
                if points.len() == 1 {
                    self.fill_circle(points[0].x as i32, points[0].y as i32, (*size * 0.5).max(1.0) as i32, c);
                } else {
                    for seg in points.windows(2) {
                        self.draw_line(seg[0], seg[1], *size, c);
                    }
                }
            }
            OverlayOp::Highlight { color, size, points } => {
                let c = parse_hex_argb(color, 96);
                let thick = (*size) * 3.2;
                for seg in points.windows(2) {
                    self.draw_line(seg[0], seg[1], thick, c);
                }
            }
            OverlayOp::Arrow { color, size, from, to } => {
                let c = parse_hex_argb(color, 255);
                let dx = to.x - from.x;
                let dy = to.y - from.y;
                if dx.hypot(dy) < 2.0 {
                    return;
                }
                let angle = dy.atan2(dx);
                let head = (*size * 3.4).max(14.0);
                let spread = std::f32::consts::PI / 6.5;
                let shaft_end = OverlayPoint { x: to.x - angle.cos() * head * 0.65, y: to.y - angle.sin() * head * 0.65 };
                self.draw_line(*from, shaft_end, *size, c);
                let left = OverlayPoint { x: to.x - head * (angle - spread).cos(), y: to.y - head * (angle - spread).sin() };
                let right = OverlayPoint { x: to.x - head * (angle + spread).cos(), y: to.y - head * (angle + spread).sin() };
                self.fill_triangle(*to, left, right, c);
            }
            OverlayOp::Rect { color, size, from, to } => {
                let x = from.x.min(to.x).round() as i32;
                let y = from.y.min(to.y).round() as i32;
                let w = (to.x - from.x).abs().round() as i32;
                let h = (to.y - from.y).abs().round() as i32;
                if w >= 2 && h >= 2 {
                    self.stroke_rect(x, y, w, h, size.round() as i32, parse_hex_argb(color, 255));
                }
            }
            OverlayOp::Ellipse { color, size, from, to } => {
                self.stroke_ellipse(*from, *to, *size, parse_hex_argb(color, 255));
            }
            OverlayOp::Blur { from, to } => {
                let x = from.x.min(to.x).round() as i32;
                let y = from.y.min(to.y).round() as i32;
                let w = (to.x - from.x).abs().round() as i32;
                let h = (to.y - from.y).abs().round() as i32;
                let block = 12;
                let mut py = y;
                while py < y + h {
                    let mut px = x;
                    while px < x + w {
                        let parity = ((px - x) / block + (py - y) / block) % 2;
                        let col = if parity == 0 { 0xE6_1E293B } else { 0xE6_334155 };
                        self.fill_rect(px, py, block.min(x + w - px), block.min(y + h - py), col);
                        px += block;
                    }
                    py += block;
                }
            }
            OverlayOp::Text { color, size, at, text } => {
                let scale = (*size / 2.5).round().clamp(2.0, 4.0) as i32;
                let tw = text.chars().count() as i32 * 6 * scale;
                let th = 7 * scale;
                let bg = if color == "#111827" { 0xEB_FFFFFF } else { 0xDB_0F172A };
                self.fill_rounded_rect(at.x as i32 - 8, at.y as i32 - 6, tw + 16, th + 12, 6, bg);
                self.draw_text(at.x as i32, at.y as i32, text, scale, parse_hex_argb(color, 255));
            }
            OverlayOp::Number { color, size, at, value } => {
                let r = (*size * 3.0).round().max(15.0) as i32;
                let cx = at.x.round() as i32;
                let cy = at.y.round() as i32;
                let fill = parse_hex_argb(color, 255);
                let border = if color == "#ffffff" { 0xFF_111827 } else { 0xFF_FFFFFF };
                let text_col = if color == "#ffffff" || color == "#f59e0b" { 0xFF_111827 } else { 0xFF_FFFFFF };
                self.fill_circle(cx, cy, r + 2, border);
                self.fill_circle(cx, cy, r, fill);
                let label = value.to_string();
                let tw = label.len() as i32 * 12;
                self.draw_text(cx - tw / 2 + 1, cy - 7, &label, 2, text_col);
            }
        }
    }
}

pub fn render_overlay(state: &OverlayState, pixels: &mut [u32]) {
    pixels.fill(0);
    let mut canvas = Canvas { buf: pixels, w: state.width as i32, h: state.height as i32 };

    // Subtle thin viewport border when actively drawing so user immediately knows input is captured
    if state.interactive {
        let border_col = if state.clip_active { 0xCC_EF4444 } else { 0x88_3B82F6 };
        canvas.stroke_rect(0, 0, state.width as i32, state.height as i32, 3, border_col);
    }

    for op in &state.ops {
        canvas.draw_op(op);
    }
    if let Some(draft) = &state.draft {
        canvas.draw_op(draft);
    }
    if let Some(td) = &state.text_draft {
        let display = format!("{}_", td.text);
        let scale = (state.stroke_size() / 2.5).round().clamp(2.0, 4.0) as i32;
        let tw = display.chars().count().max(6) as i32 * 6 * scale;
        let th = 7 * scale;
        canvas.fill_rounded_rect(td.at.x as i32 - 8, td.at.y as i32 - 6, tw + 16, th + 12, 6, 0xEE_0F172A);
        canvas.stroke_rect(td.at.x as i32 - 8, td.at.y as i32 - 6, tw + 16, th + 12, 2, 0xFF_3B82F6);
        canvas.draw_text(td.at.x as i32, td.at.y as i32, &display, scale, parse_hex_argb(state.color_hex(), 255));
    }

    // Draw floating toolbar chrome
    let (bx, by, bw, bh) = state.toolbar_bounds;
    let bar_bg = if state.interactive { 0xEB_0F172A } else { 0xBF_0F172A };
    canvas.fill_rounded_rect(bx, by, bw, bh, 12, bar_bg);
    canvas.stroke_rect(bx, by, bw, bh, 1, 0x55_94A3B8);

    for btn in &state.buttons {
        match btn.action {
            ToolbarAction::ToggleInteractive => {
                let (bg, label) = if state.interactive {
                    (0xFF_2563EB, "MARCAR")
                } else {
                    (0xFF_1E293B, "DESENHAR")
                };
                canvas.fill_rounded_rect(btn.x, btn.y, btn.w, btn.h, 7, bg);
                canvas.draw_text(btn.x + 8, btn.y + 10, label, 1, 0xFF_F8FAFC);
            }
            ToolbarAction::SelectTool(tool) => {
                let active = state.tool == tool;
                let bg = if active { 0xFF_2563EB } else { 0xFF_1E293B };
                canvas.fill_rounded_rect(btn.x, btn.y, btn.w, btn.h, 6, bg);
                let label = match tool {
                    Tool::Rect => "R",
                    Tool::Arrow => "A",
                    Tool::Ellipse => "E",
                    Tool::Pen => "P",
                    Tool::Highlight => "H",
                    Tool::Text => "T",
                    Tool::Number => "1",
                    Tool::Blur => "B",
                };
                canvas.draw_text(btn.x + 12, btn.y + 7, label, 2, 0xFF_F8FAFC);
            }
            ToolbarAction::SelectColor(idx) => {
                let argb = PALETTE[idx].1;
                let cx = btn.x + btn.w / 2;
                let cy = btn.y + btn.h / 2;
                if state.color_idx == idx {
                    canvas.fill_circle(cx, cy, 11, 0xFF_FFFFFF);
                }
                canvas.fill_circle(cx, cy, 8, argb);
            }
            ToolbarAction::SelectSize(idx) => {
                let active = state.size_idx == idx;
                let bg = if active { 0xFF_334155 } else { 0xFF_1E293B };
                canvas.fill_rounded_rect(btn.x, btn.y, btn.w, btn.h, 6, bg);
                let label = match idx {
                    0 => "FINO",
                    1 => "MEDIO",
                    _ => "GROSSO",
                };
                canvas.draw_text(btn.x + 6, btn.y + 9, label, 1, 0xFF_F8FAFC);
            }
            ToolbarAction::Undo => {
                canvas.fill_rounded_rect(btn.x, btn.y, btn.w, btn.h, 6, 0xFF_1E293B);
                canvas.draw_text(btn.x + 11, btn.y + 7, "<", 2, 0xFF_E2E8F0);
            }
            ToolbarAction::Clear => {
                canvas.fill_rounded_rect(btn.x, btn.y, btn.w, btn.h, 6, 0xFF_1E293B);
                canvas.draw_text(btn.x + 8, btn.y + 10, "LIM", 1, 0xFF_FCA5A5);
            }
            ToolbarAction::CaptureImage => {
                canvas.fill_rounded_rect(btn.x, btn.y, btn.w, btn.h, 7, 0xFF_16A34A);
                canvas.draw_text(btn.x + 12, btn.y + 10, "PRINT", 1, 0xFF_FFFFFF);
            }
            ToolbarAction::ToggleClip => {
                let (bg, label) = if state.clip_active {
                    (0xFF_DC2626, "FIM TRECHO")
                } else {
                    (0xFF_334155, "TRECHO")
                };
                canvas.fill_rounded_rect(btn.x, btn.y, btn.w, btn.h, 7, bg);
                canvas.draw_text(btn.x + 10, btn.y + 10, label, 1, 0xFF_FFFFFF);
            }
            ToolbarAction::Hide => {
                canvas.fill_rounded_rect(btn.x, btn.y, btn.w, btn.h, 6, 0xFF_334155);
                canvas.draw_text(btn.x + 9, btn.y + 7, "X", 2, 0xFF_F8FAFC);
            }
        }
    }
}

/// Compact 5x7 ASCII bitmap font (uppercase/digits/basic symbols) for zero-dependency overlay labels.
fn glyph_5x7(ch: char) -> [u8; 7] {
    match ch.to_ascii_uppercase() {
        'A' => [0b01110, 0b10001, 0b10001, 0b11111, 0b10001, 0b10001, 0b10001],
        'B' => [0b11110, 0b10001, 0b10001, 0b11110, 0b10001, 0b10001, 0b11110],
        'C' => [0b01110, 0b10001, 0b10000, 0b10000, 0b10000, 0b10001, 0b01110],
        'D' => [0b11100, 0b10010, 0b10001, 0b10001, 0b10001, 0b10010, 0b11100],
        'E' => [0b11111, 0b10000, 0b10000, 0b11110, 0b10000, 0b10000, 0b11111],
        'F' => [0b11111, 0b10000, 0b10000, 0b11110, 0b10000, 0b10000, 0b10000],
        'G' => [0b01110, 0b10001, 0b10000, 0b10111, 0b10001, 0b10001, 0b01110],
        'H' => [0b10001, 0b10001, 0b10001, 0b11111, 0b10001, 0b10001, 0b10001],
        'I' => [0b01110, 0b00100, 0b00100, 0b00100, 0b00100, 0b00100, 0b01110],
        'J' => [0b00111, 0b00010, 0b00010, 0b00010, 0b10010, 0b10010, 0b01100],
        'K' => [0b10001, 0b10010, 0b10100, 0b11000, 0b10100, 0b10010, 0b10001],
        'L' => [0b10000, 0b10000, 0b10000, 0b10000, 0b10000, 0b10000, 0b11111],
        'M' => [0b10001, 0b11011, 0b10101, 0b10101, 0b10001, 0b10001, 0b10001],
        'N' => [0b10001, 0b11001, 0b10101, 0b10011, 0b10001, 0b10001, 0b10001],
        'O' => [0b01110, 0b10001, 0b10001, 0b10001, 0b10001, 0b10001, 0b01110],
        'P' => [0b11110, 0b10001, 0b10001, 0b11110, 0b10000, 0b10000, 0b10000],
        'Q' => [0b01110, 0b10001, 0b10001, 0b10001, 0b10101, 0b10010, 0b01101],
        'R' => [0b11110, 0b10001, 0b10001, 0b11110, 0b10100, 0b10010, 0b10001],
        'S' => [0b01111, 0b10000, 0b10000, 0b01110, 0b00001, 0b00001, 0b11110],
        'T' => [0b11111, 0b00100, 0b00100, 0b00100, 0b00100, 0b00100, 0b00100],
        'U' => [0b10001, 0b10001, 0b10001, 0b10001, 0b10001, 0b10001, 0b01110],
        'V' => [0b10001, 0b10001, 0b10001, 0b10001, 0b10001, 0b01010, 0b00100],
        'W' => [0b10001, 0b10001, 0b10001, 0b10101, 0b10101, 0b11011, 0b10001],
        'X' => [0b10001, 0b10001, 0b01010, 0b00100, 0b01010, 0b10001, 0b10001],
        'Y' => [0b10001, 0b10001, 0b01010, 0b00100, 0b00100, 0b00100, 0b00100],
        'Z' => [0b11111, 0b00001, 0b00010, 0b00100, 0b01000, 0b10000, 0b11111],
        '0' => [0b01110, 0b10001, 0b10011, 0b10101, 0b11001, 0b10001, 0b01110],
        '1' => [0b00100, 0b01100, 0b00100, 0b00100, 0b00100, 0b00100, 0b01110],
        '2' => [0b01110, 0b10001, 0b00001, 0b00110, 0b01000, 0b10000, 0b11111],
        '3' => [0b11110, 0b00001, 0b00001, 0b01110, 0b00001, 0b00001, 0b11110],
        '4' => [0b00010, 0b00110, 0b01010, 0b10010, 0b11111, 0b00010, 0b00010],
        '5' => [0b11111, 0b10000, 0b11110, 0b00001, 0b00001, 0b10001, 0b01110],
        '6' => [0b01110, 0b10000, 0b11110, 0b10001, 0b10001, 0b10001, 0b01110],
        '7' => [0b11111, 0b00001, 0b00010, 0b00100, 0b01000, 0b01000, 0b01000],
        '8' => [0b01110, 0b10001, 0b10001, 0b01110, 0b10001, 0b10001, 0b01110],
        '9' => [0b01110, 0b10001, 0b10001, 0b01111, 0b00001, 0b00001, 0b01110],
        '<' => [0b00010, 0b00100, 0b01000, 0b10000, 0b01000, 0b00100, 0b00010],
        '_' => [0b00000, 0b00000, 0b00000, 0b00000, 0b00000, 0b00000, 0b11111],
        '-' => [0b00000, 0b00000, 0b00000, 0b11111, 0b00000, 0b00000, 0b00000],
        ':' => [0b00000, 0b00100, 0b00100, 0b00000, 0b00100, 0b00100, 0b00000],
        '.' => [0b00000, 0b00000, 0b00000, 0b00000, 0b00000, 0b01100, 0b01100],
        ' ' => [0; 7],
        _ => [0b01110, 0b10001, 0b00010, 0b00100, 0b00100, 0b00000, 0b00100],
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn renders_transparent_canvas_with_toolbar_and_annotations() {
        let mut state = OverlayState::new(800, 600, true);
        state.ops.push(OverlayOp::Rect {
            color: "#ef4444".into(),
            size: 4.0,
            from: OverlayPoint { x: 100.0, y: 150.0 },
            to: OverlayPoint { x: 300.0, y: 280.0 },
        });
        let mut buf = vec![0u32; 800 * 600];
        render_overlay(&state, &mut buf);
        // Inside drawn rect border has non-zero alpha
        assert_ne!(buf[150 * 800 + 150], 0);
        // Empty interior remains transparent
        assert_eq!(buf[220 * 800 + 200], 0);
        // Toolbar area has opaque/translucent pixels
        let (bx, by, _, _) = state.toolbar_bounds;
        assert_ne!(buf[(by as usize + 10) * 800 + (bx as usize + 10)], 0);
    }
}
