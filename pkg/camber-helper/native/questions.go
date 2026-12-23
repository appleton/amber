package native

type questionOption struct {
	Label, Description string
}

// Amber renders the title and description together, but only the original
// label (const) goes back to the provider. The form keys each row by const.
func questionChoices(options []questionOption) []map[string]string {
	choices := make([]map[string]string, 0, len(options))
	seen := make(map[string]bool, len(options))
	for _, opt := range options {
		if opt.Label == "" || seen[opt.Label] {
			continue
		}
		seen[opt.Label] = true
		choice := map[string]string{"const": opt.Label, "title": opt.Label}
		if opt.Description != "" {
			choice["description"] = opt.Description
		}
		choices = append(choices, choice)
	}
	return choices
}
