mod app_exit;
mod app_icon;
mod bundle_guard;
mod config_directory;
mod control;
mod desktop_notification;
mod desktop_openers;
mod dock;
mod file_tree_context_menu;
mod file_watcher;
mod helper;
mod main_events;
mod native_dialog;
mod native_menu;
mod native_quota_popover;
mod navigation;
mod remote;
mod settings;
mod shell_env;
mod startup_timing;
mod system_accent;
mod system_time;
mod terminal;
#[cfg(unix)]
mod terminal_locale;
mod terminal_shell_integration;
mod updater;
#[cfg(target_os = "macos")]
mod window_chrome;
mod window_corners;
mod window_state;

use tauri::{Emitter, Manager};

#[cfg_attr(mobile, tauri::mobile_entry_point)]
pub fn run() {
    startup_timing::mark("native.runBegin");

    // Re-exec under a worktree-named hard link so the Dock-hover tooltip shows
    // the worktree name (the tooltip follows the executable filename). Must be
    // first: on success this replaces the process image.
    dock::rename_executable_for_dock();

    // Set the per-worktree dock/menu name before AppKit launches; once
    // NSApplication caches the name it can't be changed.
    dock::set_process_name();

    // Finder launches provide launchd's minimal environment; recover the
    // user's login-shell environment (PATH, EDITOR, ...) before anything —
    // openers detection, the helper sidecar, terminals — reads or inherits it.
    shell_env::apply_user_shell_env();
    startup_timing::mark("native.shellEnvApplied");

    let mut builder = tauri::Builder::default();

    #[cfg(desktop)]
    {
        builder = builder
            .plugin(tauri_plugin_single_instance::init(|_app, _argv, _cwd| {}))
            .plugin(window_state::plugin())
            .menu(settings::build_menu)
            .on_menu_event(|app, event| {
                let emit_command =
                    |event| app.emit_to(tauri::EventTarget::webview_window("main"), event, ());
                if event.id() == remote::MENU_ID {
                    if let Some(main) = app.get_window("main") {
                        let _ = main.unminimize();
                        let _ = main.set_focus();
                        let _ = app.emit_to("main", remote::OPEN_HOSTS_EVENT, ());
                    }
                } else if event.id() == settings::OPEN_SETTINGS_MENU_ID {
                    if let Err(err) = emit_command(settings::OPEN_SETTINGS_PANEL_EVENT) {
                        eprintln!("failed to open settings panel: {err}");
                    }
                } else if event.id() == settings::OPEN_HELPER_LOGS_MENU_ID {
                    if let Err(err) = helper::open_helper_logs(app) {
                        eprintln!("failed to open helper logs: {err}");
                    }
                } else if let Some(theme_preference) =
                    settings::theme_preference_for_menu_id(event.id().as_ref())
                {
                    settings::set_desktop_theme_preference_from_menu(app.clone(), theme_preference);
                } else if event.id() == settings::NEW_CONVERSATION_MENU_ID {
                    if let Err(err) = emit_command(settings::NEW_CONVERSATION_EVENT) {
                        eprintln!("failed to emit new conversation command: {err}");
                    }
                } else if event.id() == settings::NEW_PROJECT_MENU_ID {
                    if let Err(err) = emit_command(settings::NEW_PROJECT_EVENT) {
                        eprintln!("failed to emit new project command: {err}");
                    }
                } else if event.id() == settings::OPEN_IN_IDE_MENU_ID {
                    if let Err(err) = emit_command(settings::OPEN_IN_IDE_EVENT) {
                        eprintln!("failed to emit open in IDE command: {err}");
                    }
                } else if event.id() == settings::NEW_TAB_MENU_ID {
                    if let Err(err) = emit_command(settings::NEW_TAB_EVENT) {
                        eprintln!("failed to emit new tab command: {err}");
                    }
                } else if event.id() == settings::CLOSE_TAB_MENU_ID {
                    if let Err(err) = navigation::handle_close_shortcut(app) {
                        eprintln!("failed to handle close shortcut: {err}");
                    }
                } else if event.id() == settings::REOPEN_CLOSED_TAB_MENU_ID {
                    if let Err(err) = emit_command(settings::REOPEN_CLOSED_TAB_EVENT) {
                        eprintln!("failed to emit reopen closed tab command: {err}");
                    }
                } else if event.id() == settings::SPLIT_RIGHT_MENU_ID {
                    if let Err(err) = emit_command(settings::SPLIT_RIGHT_EVENT) {
                        eprintln!("failed to emit split right command: {err}");
                    }
                } else if event.id() == settings::SPLIT_DOWN_MENU_ID {
                    if let Err(err) = emit_command(settings::SPLIT_DOWN_EVENT) {
                        eprintln!("failed to emit split down command: {err}");
                    }
                } else if event.id() == settings::TOGGLE_LEFT_SIDEBAR_MENU_ID {
                    if let Err(err) = emit_command(settings::TOGGLE_LEFT_SIDEBAR_EVENT) {
                        eprintln!("failed to emit toggle left sidebar command: {err}");
                    }
                } else if event.id() == settings::TOGGLE_RIGHT_SIDEBAR_MENU_ID {
                    if let Err(err) = emit_command(settings::TOGGLE_RIGHT_SIDEBAR_EVENT) {
                        eprintln!("failed to emit toggle right sidebar command: {err}");
                    }
                } else if event.id() == settings::TOGGLE_BOTTOM_PANEL_MENU_ID {
                    if let Err(err) = emit_command(settings::TOGGLE_BOTTOM_PANEL_EVENT) {
                        eprintln!("failed to emit toggle bottom panel command: {err}");
                    }
                } else if event.id() == settings::SELECT_PREVIOUS_TAB_MENU_ID {
                    if let Err(err) = emit_command(settings::SELECT_PREVIOUS_TAB_EVENT) {
                        eprintln!("failed to emit select previous tab command: {err}");
                    }
                } else if event.id() == settings::SELECT_NEXT_TAB_MENU_ID {
                    if let Err(err) = emit_command(settings::SELECT_NEXT_TAB_EVENT) {
                        eprintln!("failed to emit select next tab command: {err}");
                    }
                } else if event.id() == settings::SAVE_LAYOUT_AS_DEFAULT_MENU_ID {
                    if let Err(err) = emit_command(settings::SAVE_LAYOUT_AS_DEFAULT_EVENT) {
                        eprintln!("failed to emit save layout as default command: {err}");
                    }
                } else if event.id() == settings::NAVIGATE_BACK_MENU_ID {
                    if let Err(err) = emit_command(settings::NAVIGATE_BACK_EVENT) {
                        eprintln!("failed to emit navigate back command: {err}");
                    }
                } else if event.id() == settings::NAVIGATE_FORWARD_MENU_ID {
                    if let Err(err) = emit_command(settings::NAVIGATE_FORWARD_EVENT) {
                        eprintln!("failed to emit navigate forward command: {err}");
                    }
                } else if event.id() == settings::CHECK_FOR_UPDATES_MENU_ID {
                    if let Err(err) = app.emit_to("main", settings::CHECK_FOR_UPDATES_EVENT, ()) {
                        eprintln!("failed to emit check for updates command: {err}");
                    }
                } else if event.id() == settings::CHANGELOG_MENU_ID {
                    if let Err(err) = navigation::open_changelog_window(app) {
                        eprintln!("failed to open Changelog window: {err}");
                    }
                }
            });
    }

    let app = builder
        .plugin(tauri_plugin_dialog::init())
        .plugin(tauri_plugin_notification::init())
        .plugin(tauri_plugin_process::init())
        .plugin(tauri_plugin_screenshots::init())
        .plugin(tauri_plugin_shell::init())
        .manage(file_watcher::FileWatcherState::default())
        .manage(app_exit::AppExitState::default())
        .manage(main_events::MainEvents::default())
        .manage(remote::State::default())
        .manage(remote::ssh_setup::SetupState::default())
        .manage(remote::git_transfer::ActiveTransfers::default())
        .manage(helper::HelperState::default())
        .manage(control::ControlState::default())
        .manage(terminal::TerminalState::default())
        .manage(updater::DesktopUpdaterState::default())
        .manage(window_corners::WindowCornerState::default())
        .invoke_handler(|invoke| {
            if let Err(error) = remote::check_invoke_scope(
                invoke.message.webview_ref().label(),
                invoke.message.command(),
                invoke.message.payload(),
            ) {
                invoke.resolver.reject(error);
                return true;
            }
            let dispatch: fn(tauri::ipc::Invoke<tauri::Wry>) -> bool = tauri::generate_handler![
                main_events::bind_main_events,
                remote::export::save_remote_text_export,
                remote::imports::select_project_icon_file,
                remote::imports::read_clipboard_file_contents,
                remote::imports::take_dropped_file_contents,
                remote::list_remote_servers,
                remote::enroll_remote_server,
                remote::ssh_setup::list_ssh_hosts,
                remote::ssh_setup::start_remote_host_setup,
                remote::ssh_setup::cancel_remote_host_setup,
                remote::ssh_setup::run_remote_host_setup_fix,
                remote::open_remote_session,
                remote::close_remote_session,
                remote::project::project_host_call,
                remote::git_transfer::transfer_git_workspace,
                remote::git_transfer::cancel_git_workspace_transfer,
                remote::remove_remote_server,
                remote::update_remote_server,
                desktop_notification::cancel_clickable_notification,
                desktop_notification::send_clickable_notification,
                helper::helper_jsonrpc,
                helper::helper_jsonrpc_notify,
                helper::helper_jsonrpc_notification_batch_ack,
                helper::helper_jsonrpc_notification_bridge_ready,
                helper::helper_jsonrpc_respond,
                helper::helper_logs,
                helper::record_startup_diagnostic,
                helper::restart_helper,
                helper::restart_helper_debug,
                helper::show_helper_logs,
                native_dialog::show_confirm_dialog,
                native_dialog::prompt_save_file,
                window_state::complete_desktop_window_close,
                app_exit::register_desktop_exit_handler,
                app_exit::respond_to_desktop_exit,
                app_exit::restart_desktop,
                native_dialog::show_error_dialog,
                native_menu::file_icon_png,
                native_menu::system_symbol_png,
                native_menu::show_native_menu,
                native_quota_popover::close_native_quota_popover,
                native_quota_popover::show_native_quota_popover,
                native_quota_popover::update_native_quota_popover,
                navigation::open_changelog,
                navigation::open_third_party_licenses,
                settings::get_desktop_settings,
                settings::refresh_desktop_openers_cache,
                settings::take_pending_update_announcement,
                settings::set_desktop_theme_preference,
                settings::set_desktop_chat_preferences,
                settings::set_desktop_code_preferences,
                settings::set_desktop_use_neovim,
                settings::set_desktop_cursor_blink,
                settings::set_desktop_terminal_preferences,
                settings::set_desktop_tool_activity,
                settings::set_desktop_steer_with_enter,
                settings::set_desktop_window_vibrancy,
                settings::set_desktop_app_icon_variant,
                settings::set_desktop_update_channel,
                system_accent::get_system_accent_colors,
                system_time::format_conversation_times,
                window_corners::get_desktop_window_corners,
                bundle_guard::desktop_bundle_replaced,
                updater::check_desktop_update,
                updater::download_desktop_update,
                updater::install_staged_desktop_update,
                updater::switch_desktop_to_stable,
                settings::set_desktop_file_opener,
                settings::set_navigation_menu_enabled,
                settings::open_external_url,
                settings::check_file_exists,
                settings::write_text_file,
                settings::open_file,
                settings::open_assistant_config_with_opener,
                settings::open_path_with_opener,
                settings::read_text_file,
                settings::list_directory_tree,
                settings::list_directory_subtree,
                settings::get_image_file_data,
                settings::read_video_file,
                settings::read_file_preview,
                settings::read_pdf_page,
                file_tree_context_menu::file_url_pasteboard_has_files,
                file_tree_context_menu::reveal_path_in_finder,
                file_tree_context_menu::write_file_url_to_pasteboard,
                file_tree_context_menu::write_text_to_pasteboard,
                file_tree_context_menu::write_image_data_to_pasteboard,
                file_tree_context_menu::write_image_to_pasteboard,
                file_tree_context_menu::trash_path,
                file_tree_context_menu::paste_files_into_directory,
                terminal::list_assistant_terminals,
                terminal::create_assistant_terminal,
                terminal::write_assistant_terminal,
                terminal::clear_assistant_terminal,
                terminal::resize_assistant_terminal,
                terminal::delete_assistant_terminal,
                terminal::close_assistant_terminals_for_worktree,
                terminal::close_assistant_terminals_for_project,
            ];
            dispatch(invoke)
        })
        .setup(|app| {
            startup_timing::mark("native.setupBegin");

            // Sampled before anything can replace the bundle on disk; the file
            // panels in rpc/host.ts consult it (see bundle_guard.rs).
            bundle_guard::record_launch_identity();

            // Self-updater (CrabNebula Cloud feed). Desktop-only; the JS side in
            // src/updater.ts checks for releases, then the sidebar asks the user
            // to download and restart.
            #[cfg(desktop)]
            app.handle()
                .plugin(tauri_plugin_updater::Builder::new().build())?;

            let main = navigation::create_main_window(app)?;
            app.state::<remote::State>().watch_drops(&main);
            startup_timing::mark("native.windowCreated");
            settings::warm_boot_caches(app.handle());
            settings::sync_theme_menu_items_from_settings(app.handle());
            system_accent::observe_system_accent_changes(app.handle());

            // Re-apply on RunEvent::Ready after the platform sets up its icon.
            settings::apply_app_icon_variant_from_settings(app.handle());

            control::start_on_setup(app);
            helper::start_on_setup(app);
            #[cfg(target_os = "macos")]
            remote::retry_store_cleanup(app.handle());
            Ok(())
        })
        .build(tauri::generate_context!())
        .expect("error while running Amber");

    app.run(|app_handle, event| match event {
        tauri::RunEvent::Ready => {
            startup_timing::mark("native.appReady");
            #[cfg(target_os = "macos")]
            app_exit::install_quit_handler(app_handle);
            settings::apply_app_icon_variant_from_settings(app_handle);
        }
        tauri::RunEvent::WindowEvent {
            label,
            event: tauri::WindowEvent::Destroyed,
            ..
        } if label == "main" => {
            app_handle.state::<remote::State>().retire_sessions();
        }
        tauri::RunEvent::ExitRequested { code, api, .. } => {
            app_exit::on_exit_requested(app_handle, code, api);
        }
        // macOS open-URL events (e.g. camber:// deep links). Tauri v2 delivers
        // these via RunEvent::Opened when the app is already running or at launch.
        // We focus the main window and forward the URLs to the webview so the
        // frontend can react (auth callbacks, navigation targets, etc.).
        tauri::RunEvent::Opened { urls } => {
            use tauri::Manager;

            let mut forwarded_urls = Vec::new();
            for url in urls {
                if navigation::is_third_party_licenses_deep_link(&url) {
                    if let Err(err) = navigation::open_third_party_licenses_window(app_handle) {
                        eprintln!("failed to open Third Party Licenses window: {err}");
                    }
                } else if navigation::is_changelog_deep_link(&url) {
                    if let Err(err) = navigation::open_changelog_window(app_handle) {
                        eprintln!("failed to open Changelog window: {err}");
                    }
                } else {
                    forwarded_urls.push(url.to_string());
                }
            }

            if !forwarded_urls.is_empty() {
                if let Some(window) = app_handle.get_window("main") {
                    let _ = window.unminimize();
                    let _ = window.set_focus();
                }
                if let Err(err) =
                    main_events::send(app_handle, settings::DEEP_LINK_EVENT, &forwarded_urls)
                {
                    eprintln!("failed to emit deep-link event: {err}");
                }
            }
        }
        _ => {}
    });
}
