import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { existsSync, readFileSync, writeFileSync } from "node:fs";
import { basename, dirname, join } from "node:path";

// Compiled only into the runner's disposable snapshot adapter, like 6I-appkit.
// The console session can be locked overnight. macOS then refuses to activate
// any app, so a real activation cannot produce a focused window. The "key"
// and "resign" actions call the window delegate's own AppKit callbacks, which
// tao turns into the same WindowEvent::Focused the desktop shell listens to.
// "activate" performs a real activation. Use it only on a dedicated host.
export function installAppKit6K(state) {
  const adapter = join(
    state,
    basename(dirname(state)),
    "ui/apps/desktop-assistant/src-tauri/src/parity_snapshot.rs",
  );
  const source = join(state, "6K-appkit.m");
  const bundle = join(state, "6K-appkit.bundle");
  writeFileSync(source, driver);
  execFileSync("clang", [
    "-fobjc-arc",
    "-fblocks",
    "-bundle",
    "-framework",
    "AppKit",
    source,
    "-o",
    bundle,
  ]);
  const marker = "let (tx, rx) = tokio::sync::oneshot::channel();";
  const original = readFileSync(adapter, "utf8");
  assert.equal(original.split(marker).length, 2);
  writeFileSync(
    adapter,
    original.replace(
      marker,
      `
    static SIX_K: std::sync::Once = std::sync::Once::new();
    SIX_K.call_once(|| {
        let config = std::path::PathBuf::from(std::env::var("CAMBER_ASSISTANT_CONFIG_PATH").unwrap());
        let bundle = config.with_file_name("6K-appkit.bundle");
        let name = std::ffi::CString::new(bundle.to_str().unwrap()).unwrap();
        unsafe extern "C" { fn dlopen(path: *const std::ffi::c_char, mode: i32) -> *mut std::ffi::c_void; }
        assert!(!unsafe { dlopen(name.as_ptr(), 2) }.is_null());
    });
    ` + marker,
    ),
  );
}

let sequence = 0;
// Returns the AppKit state after the action has been applied on the main thread.
export async function appKit({ state, waitUntil }, action) {
  const name = `6K-appkit-${++sequence}`;
  const file = join(state, name + ".json");
  writeFileSync(join(state, "6K-action.json"), JSON.stringify({ action, name }), {
    flag: "wx",
    mode: 0o600,
  });
  await waitUntil(() => existsSync(file), "AppKit " + action);
  return JSON.parse(readFileSync(file));
}

// Log every native notification command with its body, before the original
// operation runs. The JS-level notifier cannot be wrapped: Tauri freezes invoke.
export function installNotificationLog(state) {
  const file = join(
    state,
    basename(dirname(state)),
    "ui/apps/desktop-assistant/src-tauri/src/desktop_notification.rs",
  );
  let source = readFileSync(file, "utf8");
  for (const [invocation, record] of [
    [
      "send_clickable_notification_impl(app, id, title, body).await",
      `six_k_record("send", id, &body);`,
    ],
    ["cancel_clickable_notification_impl(id).await", `six_k_record("cancel", id, "");`],
  ]) {
    assert.equal(source.split(invocation).length, 2);
    source = source.replace(invocation, `${record}\n    ${invocation}`);
  }
  writeFileSync(
    file,
    source +
      `
fn six_k_record(action: &str, id: u32, body: &str) {
    use std::io::Write;
    let config = std::path::PathBuf::from(std::env::var_os("CAMBER_ASSISTANT_CONFIG_PATH").unwrap());
    let at = std::time::SystemTime::now().duration_since(std::time::UNIX_EPOCH).unwrap().as_millis();
    let mut log = std::fs::OpenOptions::new().append(true).open(config.with_file_name("6K-notifications.jsonl")).unwrap();
    writeln!(log, "{}", serde_json::json!({"action": action, "id": id, "body": body, "at": at as u64})).unwrap();
}
`,
  );
  writeFileSync(join(state, "6K-notifications.jsonl"), "", { flag: "wx", mode: 0o600 });
}

export function notificationLog(state) {
  return readFileSync(join(state, "6K-notifications.jsonl"), "utf8")
    .split("\n")
    .filter(Boolean)
    .map((line) => JSON.parse(line));
}

// Notification ids are allocated by the webview per process. Compare the
// order of sends and cancels and pair each cancel with its send by position.
export function normalizeNotifications(entries) {
  const ids = new Map();
  return entries.map(({ action, id, body }) => {
    if (!ids.has(id)) ids.set(id, `n${ids.size + 1}`);
    return action === "send" ? `send ${ids.get(id)} ${body}` : `cancel ${ids.get(id)}`;
  });
}

const driver = `
#import <AppKit/AppKit.h>
static NSWindow *mainWindow(void) {
  NSWindow *window=NSApp.mainWindow;
  if (!window) for (NSWindow *candidate in NSApp.windows) {
    if (candidate.canBecomeMainWindow) {window=candidate; break;}
  }
  return window;
}
__attribute__((constructor)) static void install(void) {
  NSString *state=NSProcessInfo.processInfo.environment[@"CAMBER_ASSISTANT_CONFIG_PATH"].stringByDeletingLastPathComponent;
  NSString *file=[state stringByAppendingPathComponent:@"6K-action.json"];
  dispatch_async(dispatch_get_main_queue(), ^{
    NSTimer *timer=[NSTimer timerWithTimeInterval:0.1 repeats:YES block:^(NSTimer *timer) {
      NSData *data=[NSData dataWithContentsOfFile:file];
      if (!data) return;
      NSDictionary *req=[NSJSONSerialization JSONObjectWithData:data options:0 error:nil];
      if (!req) return;
      NSString *action=req[@"action"];
      NSWindow *window=mainWindow();
      id<NSWindowDelegate> delegate=window.delegate;
      if ([action isEqual:@"hide"]) [NSApp hide:nil];
      if ([action isEqual:@"unhide"]) [NSApp unhide:nil];
      if ([action isEqual:@"activate"]) {
        [NSApp unhide:nil];
        [NSApp activateIgnoringOtherApps:YES];
        [window makeKeyAndOrderFront:nil];
      }
      if ([action isEqual:@"key"] && [delegate respondsToSelector:@selector(windowDidBecomeKey:)])
        [delegate windowDidBecomeKey:[NSNotification notificationWithName:NSWindowDidBecomeKeyNotification object:window]];
      if ([action isEqual:@"resign"] && [delegate respondsToSelector:@selector(windowDidResignKey:)])
        [delegate windowDidResignKey:[NSNotification notificationWithName:NSWindowDidResignKeyNotification object:window]];
      [[NSFileManager defaultManager] removeItemAtPath:file error:nil];
      // Let AppKit and tao deliver the resulting window events first.
      dispatch_after(dispatch_time(DISPATCH_TIME_NOW, 300*NSEC_PER_MSEC), dispatch_get_main_queue(), ^{
        NSDictionary *result=@{
          @"action":action,
          @"appActive":@(NSApp.active),
          @"appHidden":@(NSApp.hidden),
          @"keyWindow":@(NSApp.keyWindow!=nil),
          @"windowVisible":@(window.visible),
          @"dock":NSApp.dockTile.badgeLabel ?: @""
        };
        [[NSJSONSerialization dataWithJSONObject:result options:0 error:nil]
          writeToFile:[state stringByAppendingPathComponent:[req[@"name"] stringByAppendingString:@".json"]] atomically:YES];
      });
    }];
    [NSRunLoop.mainRunLoop addTimer:timer forMode:NSRunLoopCommonModes];
  });
}`;
