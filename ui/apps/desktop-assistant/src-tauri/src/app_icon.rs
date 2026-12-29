//! Runtime selection of the macOS app icon. AmberQA can tint the selected
//! artwork so worktree instances are easy to identify in the Dock.

use serde::{Deserialize, Serialize};
use tauri::AppHandle;

/// The Dock never draws the icon larger than this.
#[cfg(target_os = "macos")]
const ICON_SIZE: usize = 512;

#[derive(Debug, Clone, Copy, Default, Deserialize, PartialEq, Eq, Serialize)]
#[serde(rename_all = "camelCase")]
pub enum AppIconVariant {
    #[default]
    Default,
    Plain,
}

/// Apply the icon to the running app on AppKit's main thread.
pub fn apply(app_handle: &AppHandle, variant: AppIconVariant) {
    let color = crate::identity::var("AMBERQA_DOCK_ICON_COLOR").ok();
    if let Err(err) = app_handle.run_on_main_thread(move || {
        platform::apply(variant, color.as_deref().filter(|color| !color.is_empty()))
    }) {
        eprintln!("failed to schedule app icon work on the main thread: {err}");
    }
}

#[cfg(not(target_os = "macos"))]
mod platform {
    pub fn apply(_variant: super::AppIconVariant, _color: Option<&str>) {}
}

#[cfg(target_os = "macos")]
mod platform {
    use super::{AppIconVariant, ICON_SIZE};
    use objc2::rc::Retained;
    use objc2::runtime::AnyObject;
    use objc2::{class, msg_send, AllocAnyThread};
    use objc2_app_kit::{
        NSBitmapImageRep, NSCompositingOperation, NSDeviceRGBColorSpace, NSGraphicsContext,
        NSImage, NSWorkspace,
    };
    use objc2_foundation::{NSData, NSPoint, NSRect, NSSize, NSString};

    /// The icon Tauri bundles, embedded so an unbundled `tauri dev` build — what
    /// amberqa launches — still has artwork to tint.
    const EMBEDDED_ICON_PNG: &[u8] = include_bytes!("../icons/icon.png");

    const PLAIN_ICON_PNG: &[u8] = include_bytes!("../icons/icon-plain.png");

    pub fn apply(variant: AppIconVariant, color: Option<&str>) {
        let image = match variant {
            AppIconVariant::Default => match (bundle_application_path(), color) {
                (Some(_), None) => None,
                (Some(path), Some(_)) => {
                    Some(NSWorkspace::sharedWorkspace().iconForFile(&NSString::from_str(&path)))
                }
                (None, _) => icon_from_png(EMBEDDED_ICON_PNG),
            },
            AppIconVariant::Plain => icon_from_png(PLAIN_ICON_PNG),
        };

        let tinted = color
            .zip(image.as_deref())
            .and_then(|(color, image)| tinted_icon(image, color));

        unsafe {
            let app: *mut AnyObject = msg_send![class!(NSApplication), sharedApplication];
            if app.is_null() {
                return;
            }
            // Passing nil restores the icon compiled into the bundle.
            let icon: *const NSImage = tinted
                .as_deref()
                .or(image.as_deref())
                .map_or(std::ptr::null(), |image| image as *const NSImage);
            let _: () = msg_send![app, setApplicationIconImage: icon];
        }
    }

    fn tinted_icon(icon: &NSImage, color: &str) -> Option<Retained<NSImage>> {
        let target = hex_to_hue_saturation(color)?;
        let rep = draw(icon, ICON_SIZE)?;
        recolor(&rep, target);
        let side = ICON_SIZE as f64;
        let image = NSImage::initWithSize(NSImage::alloc(), NSSize::new(side, side));
        image.addRepresentation(&rep);
        Some(image)
    }

    fn icon_from_png(bytes: &[u8]) -> Option<Retained<NSImage>> {
        NSImage::initWithData(NSImage::alloc(), &NSData::with_bytes(bytes))
    }

    fn bundle_application_path() -> Option<String> {
        unsafe {
            let bundle: *mut AnyObject = msg_send![class!(NSBundle), mainBundle];
            if bundle.is_null() {
                return None;
            }
            let path: *const NSString = msg_send![bundle, bundlePath];
            // NSWorkspace would return a generic folder icon for an unbundled dev build.
            path.as_ref()
                .map(|path| path.to_string())
                .filter(|path| path.ends_with(".app"))
        }
    }

    /// Rasterise the padded macOS artwork into an editable RGBA bitmap.
    fn draw(image: &NSImage, size: usize) -> Option<Retained<NSBitmapImageRep>> {
        let side = size as f64;
        let rep = unsafe {
            NSBitmapImageRep::initWithBitmapDataPlanes_pixelsWide_pixelsHigh_bitsPerSample_samplesPerPixel_hasAlpha_isPlanar_colorSpaceName_bytesPerRow_bitsPerPixel(
                NSBitmapImageRep::alloc(),
                std::ptr::null_mut(),
                size as isize,
                size as isize,
                8,
                4,
                true,
                false,
                NSDeviceRGBColorSpace,
                0,
                0,
            )
        }?;

        rep.setSize(NSSize::new(side, side));
        NSGraphicsContext::saveGraphicsState_class();
        NSGraphicsContext::setCurrentContext(
            NSGraphicsContext::graphicsContextWithBitmapImageRep(&rep).as_deref(),
        );
        image.drawInRect_fromRect_operation_fraction(
            NSRect::new(NSPoint::new(0.0, 0.0), NSSize::new(side, side)),
            NSRect::ZERO,
            NSCompositingOperation::SourceOver,
            1.0,
        );
        NSGraphicsContext::restoreGraphicsState_class();
        Some(rep)
    }

    /// Rotate the hue and rescale the saturation to the worktree colour.
    fn recolor(rep: &NSBitmapImageRep, (target_hue, target_saturation): (f32, f32)) {
        let width = rep.pixelsWide() as usize;
        let height = rep.pixelsHigh() as usize;
        let stride = rep.bytesPerRow() as usize;
        let data = rep.bitmapData();
        if data.is_null() || width == 0 || height == 0 {
            return;
        }

        // The rep is 8-bit RGBA, so every pixel is 4 bytes from the row start.
        let pixels = unsafe { std::slice::from_raw_parts_mut(data, stride * height) };
        let Some((source_hue, source_saturation)) =
            dominant_hue_saturation(pixels, width, height, stride)
        else {
            return;
        };

        let rotation = target_hue - source_hue;
        let saturation_scale = if source_saturation > 0.0 {
            target_saturation / source_saturation
        } else {
            1.0
        };

        for row in 0..height {
            for column in 0..width {
                let offset = row * stride + column * 4;
                let (hue, saturation, value) = rgb_to_hsv(
                    pixels[offset] as f32 / 255.0,
                    pixels[offset + 1] as f32 / 255.0,
                    pixels[offset + 2] as f32 / 255.0,
                );
                let saturation = (saturation * saturation_scale).clamp(0.0, 1.0);
                let (red, green, blue) =
                    hsv_to_rgb((hue + rotation).rem_euclid(1.0), saturation, value);
                pixels[offset] = (red * 255.0).round() as u8;
                pixels[offset + 1] = (green * 255.0).round() as u8;
                pixels[offset + 2] = (blue * 255.0).round() as u8;
            }
        }
    }

    /// Median hue and saturation of the plate — the opaque, saturated pixels.
    ///
    /// Median rather than mean so the glass highlights and the anti-aliased
    /// edges, which sit at every hue, cannot drag the result off the plate.
    fn dominant_hue_saturation(
        pixels: &[u8],
        width: usize,
        height: usize,
        stride: usize,
    ) -> Option<(f32, f32)> {
        const BUCKETS: usize = 360;
        const MIN_ALPHA: u8 = 128;
        const MIN_SATURATION: f32 = 0.25;

        let mut hues = [0u32; BUCKETS];
        let mut saturations = [0u32; BUCKETS];
        let mut counted = 0u32;

        for row in 0..height {
            for column in 0..width {
                let offset = row * stride + column * 4;
                if pixels[offset + 3] < MIN_ALPHA {
                    continue;
                }
                let (hue, saturation, _) = rgb_to_hsv(
                    pixels[offset] as f32 / 255.0,
                    pixels[offset + 1] as f32 / 255.0,
                    pixels[offset + 2] as f32 / 255.0,
                );
                if saturation < MIN_SATURATION {
                    continue;
                }
                hues[bucket::<BUCKETS>(hue)] += 1;
                saturations[bucket::<BUCKETS>(saturation)] += 1;
                counted += 1;
            }
        }

        if counted == 0 {
            return None;
        }
        Some((
            median::<BUCKETS>(&hues, counted),
            median::<BUCKETS>(&saturations, counted),
        ))
    }

    fn bucket<const BUCKETS: usize>(value: f32) -> usize {
        ((value * BUCKETS as f32) as usize).min(BUCKETS - 1)
    }

    fn median<const BUCKETS: usize>(histogram: &[u32; BUCKETS], total: u32) -> f32 {
        let mut seen = 0u32;
        for (index, count) in histogram.iter().enumerate() {
            seen += count;
            if seen * 2 >= total {
                return (index as f32 + 0.5) / BUCKETS as f32;
            }
        }
        0.0
    }

    fn hex_to_hue_saturation(hex: &str) -> Option<(f32, f32)> {
        let hex = hex.strip_prefix('#').unwrap_or(hex);
        if hex.len() != 6 {
            return None;
        }
        let channel = |index: usize| {
            u8::from_str_radix(&hex[index..index + 2], 16)
                .ok()
                .map(|value| value as f32 / 255.0)
        };
        let (hue, saturation, _) = rgb_to_hsv(channel(0)?, channel(2)?, channel(4)?);
        Some((hue, saturation))
    }

    fn rgb_to_hsv(red: f32, green: f32, blue: f32) -> (f32, f32, f32) {
        let max = red.max(green).max(blue);
        let min = red.min(green).min(blue);
        let delta = max - min;

        let hue = if delta == 0.0 {
            0.0
        } else if max == red {
            ((green - blue) / delta).rem_euclid(6.0)
        } else if max == green {
            (blue - red) / delta + 2.0
        } else {
            (red - green) / delta + 4.0
        } / 6.0;

        let saturation = if max == 0.0 { 0.0 } else { delta / max };
        (hue, saturation, max)
    }

    fn hsv_to_rgb(hue: f32, saturation: f32, value: f32) -> (f32, f32, f32) {
        if saturation == 0.0 {
            return (value, value, value);
        }
        let sector = hue * 6.0;
        let index = sector.floor();
        let fraction = sector - index;
        let p = value * (1.0 - saturation);
        let q = value * (1.0 - fraction * saturation);
        let t = value * (1.0 - (1.0 - fraction) * saturation);

        match index as i32 % 6 {
            0 => (value, t, p),
            1 => (q, value, p),
            2 => (p, value, t),
            3 => (p, q, value),
            4 => (t, p, value),
            _ => (value, p, q),
        }
    }
}
