package embyfin

import "context"

// UserSettings is one account and every setting the server keeps for it, each by the server's own name and as the server sent it: a switch, a
// number that keeps its digits (json.Number), a word or a list. A setting the server sent no value for is left out.
type UserSettings struct {
	ID   string
	Name string
	// Policy is what the account may do and see, which an administrator sets.
	Policy map[string]any
	// Configuration is the account's own preferences. Its PIN (Emby's ProfilePin) is left out: it is a secret.
	Configuration map[string]any
}

// userDocument is an account as either server lists it, of which only what names it and its settings is read.
type userDocument struct {
	ID            string         `json:"Id"`
	Name          string         `json:"Name"`
	Policy        map[string]any `json:"Policy"`
	Configuration map[string]any `json:"Configuration"`
}

// UserSettings reads every account's settings as the server's own JSON and not into the typed client's model, which knows only the settings of
// the version it was generated from: a newer server's other settings would not be listed.
func (c *Client) UserSettings(ctx context.Context) ([]UserSettings, error) {
	var users []userDocument
	if c.isEmby() {
		var page struct {
			Items []userDocument `json:"Items"`
		}
		if err := c.document(ctx, "/Users/Query", "the server's accounts", &page); err != nil {
			return nil, err
		}
		users = page.Items
	} else if err := c.document(ctx, "/Users", "the server's accounts", &users); err != nil {
		return nil, err
	}

	accounts := make([]UserSettings, 0, len(users))
	for _, u := range users {
		accounts = append(accounts, UserSettings{ID: u.ID, Name: u.Name, Policy: userSettings(u.Policy), Configuration: userSettings(u.Configuration)})
	}

	return accounts, nil
}

// userSettings is an account's settings with the ones that have no value, and its PIN, left out.
func userSettings(settings map[string]any) map[string]any {
	out := make(map[string]any, len(settings))
	for name, value := range settings {
		if value != nil && name != "ProfilePin" {
			out[name] = value
		}
	}

	return out
}
