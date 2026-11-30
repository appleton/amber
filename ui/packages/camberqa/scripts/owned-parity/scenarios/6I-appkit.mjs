import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { existsSync, readFileSync, writeFileSync } from "node:fs";
import { basename, dirname, join } from "node:path";

// Compiled only into each disposable build's snapshot adapter. AppKit owns
// the alert, the Dock tile and the window. All operations stay in this process.
export function installAppKit(state) {
  const adapter = join(
    state,
    basename(dirname(state)),
    "ui/apps/desktop-assistant/src-tauri/src/parity_snapshot.rs",
  );
  const source = join(state, "6I-appkit.m");
  const bundle = join(state, "6I-appkit.bundle");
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
    static SIX_I: std::sync::Once = std::sync::Once::new();
    SIX_I.call_once(|| {
        let config = std::path::PathBuf::from(std::env::var("CAMBER_ASSISTANT_CONFIG_PATH").unwrap());
        let bundle = config.with_file_name("6I-appkit.bundle");
        let name = std::ffi::CString::new(bundle.to_str().unwrap()).unwrap();
        unsafe extern "C" { fn dlopen(path: *const std::ffi::c_char, mode: i32) -> *mut std::ffi::c_void; }
        assert!(!unsafe { dlopen(name.as_ptr(), 2) }.is_null());
    });
    ` + marker,
    ),
  );
}

export function requestNative({ state }, action, name, target, button) {
  writeFileSync(join(state, "6I-action.json"), JSON.stringify({ action, name, target, button }), {
    flag: "wx",
    mode: 0o600,
  });
}

export async function nativeResult({ state, waitUntil, record }, name) {
  const file = join(state, name + ".json");
  await waitUntil(() => existsSync(file), "private AppKit " + name);
  const result = JSON.parse(readFileSync(file));
  record(name, result);
  return result;
}

// Tauri's JS invoke property is immutable. Count actual command arrivals in
// this disposable binary, immediately before the original native operation.
export function installNotificationObserver(state) {
  const file = join(
    state,
    basename(dirname(state)),
    "ui/apps/desktop-assistant/src-tauri/src/desktop_notification.rs",
  );
  let source = readFileSync(file, "utf8");
  for (const [action, invocation] of [
    ["send", "send_clickable_notification_impl(app, id, title, body).await"],
    ["cancel", "cancel_clickable_notification_impl(id).await"],
  ]) {
    assert.equal(source.split(invocation).length, 2);
    source = source.replace(invocation, `six_i_record("${action}");\n    ${invocation}`);
  }
  writeFileSync(
    file,
    source +
      `
fn six_i_record(action: &str) {
    use std::io::Write;
    let config = std::path::PathBuf::from(std::env::var_os("CAMBER_ASSISTANT_CONFIG_PATH").unwrap());
    let mut log = std::fs::OpenOptions::new().append(true).open(config.with_file_name("notification-calls.txt")).unwrap();
    writeln!(log, "{action}").unwrap();
}
`,
  );
  writeFileSync(join(state, "notification-calls.txt"), "", { flag: "wx", mode: 0o600 });
}

const driver = `
#import <AppKit/AppKit.h>
static void scan(NSView *view, NSMutableArray *texts, NSMutableArray *buttons) {
  if ([view isKindOfClass:NSTextField.class]) [texts addObject:((NSTextField *)view).stringValue];
  if ([view isKindOfClass:NSButton.class]) [buttons addObject:view];
  for (NSView *child in view.subviews) scan(child,texts,buttons);
}
__attribute__((constructor)) static void install(void) {
  NSString *state=NSProcessInfo.processInfo.environment[@"CAMBER_ASSISTANT_CONFIG_PATH"].stringByDeletingLastPathComponent;
  NSString *file=[state stringByAppendingPathComponent:@"6I-action.json"];
  dispatch_async(dispatch_get_main_queue(), ^{
    NSTimer *timer=[NSTimer timerWithTimeInterval:0.1 repeats:YES block:^(NSTimer *timer) {
      NSData *data=[NSData dataWithContentsOfFile:file];
      if (!data) return;
      NSDictionary *req=[NSJSONSerialization JSONObjectWithData:data options:0 error:nil];
      if (!req) return;
      NSDictionary *result;
      if ([req[@"action"] isEqual:@"confirm"]) {
        NSWindow *window=NSApp.modalWindow;
        if (!window) return;
        NSMutableArray *texts=[NSMutableArray array], *buttons=[NSMutableArray array];
        scan(window.contentView,texts,buttons);
        if (![texts containsObject:req[@"target"]]) return;
        NSButton *confirm=nil;
        for (NSButton *button in buttons) if ([button.title isEqual:req[@"button"]] && button.enabled) confirm=button;
        if (!confirm) return;
        result=@{@"texts":texts,@"button":confirm.title};
        [confirm performClick:nil];
      } else {
        NSWindow *window=NSApp.mainWindow;
        if (!window) for (NSWindow *candidate in NSApp.windows) {
          if (candidate.canBecomeMainWindow) {window=candidate; break;}
        }
        static NSInteger attempts=0;
        if ([req[@"action"] isEqual:@"unfocus"]) [NSApp hide:nil];
        if ([req[@"action"] isEqual:@"focus"]) {
          [NSApp unhide:nil];
          [NSRunningApplication.currentApplication activateWithOptions:NSApplicationActivateAllWindows | NSApplicationActivateIgnoringOtherApps];
          [NSApp activateIgnoringOtherApps:YES];
          [window makeKeyAndOrderFront:nil];
        }
        BOOL focused=NSApp.active && NSApp.keyWindow!=nil;
        if ((([req[@"action"] isEqual:@"focus"] && !focused) ||
             ([req[@"action"] isEqual:@"unfocus"] && focused)) && ++attempts < 20) return;
        attempts=0;
        result=@{@"focused":[NSNumber numberWithBool:focused],@"dock":NSApp.dockTile.badgeLabel ?: @""};
      }
      [[NSFileManager defaultManager] removeItemAtPath:file error:nil];
      [[NSJSONSerialization dataWithJSONObject:result options:0 error:nil]
        writeToFile:[state stringByAppendingPathComponent:[req[@"name"] stringByAppendingString:@".json"]] atomically:YES];
    }];
    [NSRunLoop.mainRunLoop addTimer:timer forMode:NSRunLoopCommonModes];
    [NSRunLoop.mainRunLoop addTimer:timer forMode:NSModalPanelRunLoopMode];
  });
}`;
