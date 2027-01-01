#[derive(serde::Serialize)]
pub struct ConversationTime {
    label: String,
    title: String,
}

// WKWebView's locale can omit the user's clock and date overrides. Use the
// viewing Mac's calendar and share the formatters across all visible rows.
#[tauri::command]
pub fn format_conversation_times(timestamps: Vec<i64>) -> Vec<ConversationTime> {
    #[cfg(target_os = "macos")]
    {
        use objc2_foundation::{NSCalendar, NSDate, NSDateFormatter, NSDateFormatterStyle};

        let calendar = NSCalendar::currentCalendar();
        let time = NSDateFormatter::new();
        time.setTimeStyle(NSDateFormatterStyle::ShortStyle);
        let date = NSDateFormatter::new();
        date.setDateStyle(NSDateFormatterStyle::ShortStyle);
        let full = NSDateFormatter::new();
        full.setDateStyle(NSDateFormatterStyle::ShortStyle);
        full.setTimeStyle(NSDateFormatterStyle::MediumStyle);

        timestamps
            .into_iter()
            .map(|ms| {
                let instant = NSDate::dateWithTimeIntervalSince1970(ms as f64 / 1000.0);
                let formatter = if calendar.isDateInToday(&instant) {
                    &time
                } else {
                    &date
                };
                ConversationTime {
                    label: formatter.stringFromDate(&instant).to_string(),
                    title: full.stringFromDate(&instant).to_string(),
                }
            })
            .collect()
    }
    #[cfg(not(target_os = "macos"))]
    {
        let _ = timestamps;
        Vec::new()
    }
}
