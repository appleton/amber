import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { existsSync, readFileSync, writeFileSync } from "node:fs";
import { basename, dirname, join } from "node:path";

// Install in the runner's existing private snapshot adapter only. AppKit's tracking
// loop belongs to this process. Never use global input or the system pasteboard.
export function installMenuDriver(state) {
  const root = dirname(state);
  const adapter = join(
    state,
    basename(root),
    "ui/apps/desktop-assistant/src-tauri/src/parity_snapshot.rs",
  );
  const contents = readFileSync(adapter, "utf8");
  const marker = "let (tx, rx) = tokio::sync::oneshot::channel();";
  assert.equal(contents.split(marker).length, 2);
  const source = join(state, "menu-driver.m");
  const bundle = join(state, "menu-driver.bundle");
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
  writeFileSync(
    adapter,
    contents.replace(
      marker,
      `
    static LOAD: std::sync::Once = std::sync::Once::new();
    LOAD.call_once(|| {
        let state = std::path::PathBuf::from(std::env::var("CAMBER_ASSISTANT_CONFIG_PATH").unwrap());
        let path = state.with_file_name("menu-driver.bundle");
        let name = std::ffi::CString::new(path.to_str().unwrap()).unwrap();
        unsafe extern "C" { fn dlopen(path: *const std::ffi::c_char, mode: i32) -> *mut std::ffi::c_void; }
        assert!(!unsafe { dlopen(name.as_ptr(), 2) }.is_null());
    });
    ` + marker,
    ),
  );
}

export async function useMenu({ state, record, waitUntil }, name, title, open, star = false) {
  const request = join(state, "6H-menu-request.json");
  const response = join(state, name + ".json");
  assert(!existsSync(response));
  writeFileSync(request, JSON.stringify({ title, name, star }), { flag: "wx", mode: 0o600 });
  await open();
  await waitUntil(() => existsSync(response), "AppKit menu " + name);
  const result = JSON.parse(readFileSync(response));
  record(name, result);
  assert.equal(result.performed, true, JSON.stringify(result));
}

const driver = `
#import <AppKit/AppKit.h>

static void inspectMenu(NSMenu *menu, NSString *title, NSMutableArray *items,
                        NSMutableArray<NSMenuItem *> *matches) {
  for (NSMenuItem *item in menu.itemArray) {
    if (item.separatorItem) continue;
    NSMutableArray *children = [NSMutableArray array];
    [items addObject:@{@"title":item.title, @"enabled":@(item.enabled),
                       @"shortcut":item.keyEquivalent, @"modifiers":@(item.keyEquivalentModifierMask),
                       @"children":children}];
    if (item.submenu) inspectMenu(item.submenu, title, children, matches);
    else if ([item.title isEqual:title] && item.enabled) [matches addObject:item];
  }
}

__attribute__((constructor)) static void registerDriver(void) {
  NSString *state = NSProcessInfo.processInfo.environment[@"CAMBER_ASSISTANT_CONFIG_PATH"].stringByDeletingLastPathComponent;
  NSString *path = [state stringByAppendingPathComponent:@"6H-menu-request.json"];
  [NSNotificationCenter.defaultCenter addObserverForName:NSMenuDidBeginTrackingNotification
    object:nil queue:nil usingBlock:^(NSNotification *note) {
      NSData *data = [NSData dataWithContentsOfFile:path];
      if (!data) return;
      NSDictionary *req = [NSJSONSerialization JSONObjectWithData:data options:0 error:nil];
      [[NSFileManager defaultManager] removeItemAtPath:path error:nil];
      NSMenu *root = note.object;
      // Use the actual AppKit targets after menu tracking starts. The star
      // is an NSButton with a separate target from its owning NSMenuItem.
      NSTimer *timer = [NSTimer timerWithTimeInterval:0.1 repeats:NO block:^(NSTimer *unused) {
        NSMutableArray *items = [NSMutableArray array], *matches = [NSMutableArray array];
        inspectMenu(root, req[@"title"], items, matches);
        NSMenuItem *item = matches.count == 1 ? matches.firstObject : nil;
        BOOL performed = NO;
        if (item && [req[@"star"] boolValue]) {
          for (NSView *v in item.view.subviews) {
            if ([v isKindOfClass:NSButton.class] && [v.accessibilityLabel isEqual:@"Use by default"]) {
              [(NSButton *)v performClick:nil]; performed = YES; break;
            }
          }
        } else if (item) {
          [item.menu performActionForItemAtIndex:[item.menu indexOfItem:item]]; performed = YES;
        }
        [root cancelTracking];
        NSDictionary *result = @{@"items":items, @"performed":@(performed)};
        NSData *out = [NSJSONSerialization dataWithJSONObject:result options:0 error:nil];
        [out writeToFile:[state stringByAppendingPathComponent:[req[@"name"] stringByAppendingString:@".json"]] atomically:YES];
      }];
      [NSRunLoop.currentRunLoop addTimer:timer forMode:NSEventTrackingRunLoopMode];
    }];
}
`;
