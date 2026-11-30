// Compiled only into the runner's disposable checkouts, identically on all revisions.
use base64::Engine;
use block2::RcBlock;
use objc2::{msg_send, runtime::AnyObject, AnyThread};
use objc2_app_kit::{NSBitmapImageFileType, NSBitmapImageRep, NSImage};
use objc2_foundation::NSDictionary;
use std::cell::RefCell;
use std::ptr;

#[tauri::command]
pub async fn parity_snapshot(window: tauri::WebviewWindow) -> Result<String, String> {
    let (tx, rx) = tokio::sync::oneshot::channel();
    window.with_webview(move |webview| {
        let tx = RefCell::new(Some(tx));
        let done = RcBlock::new(move |image: *mut NSImage, _: *mut AnyObject| {
            let png = unsafe { image.as_ref() }
                .and_then(|image| image.TIFFRepresentation())
                .and_then(|data| NSBitmapImageRep::initWithData(NSBitmapImageRep::alloc(), &data))
                .and_then(|rep| unsafe { rep.representationUsingType_properties(NSBitmapImageFileType::PNG, &NSDictionary::new()) });
            if let Some(tx) = tx.take() {
                let _ = tx.send(png.map(|data| base64::engine::general_purpose::STANDARD.encode(data.to_vec())));
            }
        });
        unsafe {
            let _: () = msg_send![&*(webview.inner() as *const AnyObject), takeSnapshotWithConfiguration: ptr::null::<AnyObject>(), completionHandler: &*done];
        }
    }).map_err(|err| err.to_string())?;
    rx.await
        .map_err(|err| err.to_string())?
        .ok_or_else(|| "WebKit returned no snapshot".into())
}
