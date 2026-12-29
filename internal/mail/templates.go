// Copyright (C) 2026 The Nebla contributors
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program.  If not, see <https://www.gnu.org/licenses/>.

package mail

import (
	"bytes"
	_ "embed"
	"html/template"
	"strconv"
	"strings"
	text "text/template"
)

//go:embed lockup.png
var logo []byte

//go:embed message.html
var layout string

var htmlTemplate = template.Must(template.New("message").Parse(layout))
var plainTemplate = text.Must(text.New("message").Parse(`{{.Title}}

{{.Body}}
{{range .Details}}
{{.Label}}: {{.Value}}{{end}}{{if .More}}
{{.More}}{{end}}
{{if .Action}}
{{.Action}}
{{.URL}}
{{end}}{{if .Note}}
{{.Note}}
{{end}}
Nebla
`))

type detail struct{ Label, Value string }
type Message struct {
	Subject, Title, Body, Action, URL, Note string
	Details                                 []detail
	More                                    string // under the details
}

func (m Message) render() (string, string, error) {
	var html, plain bytes.Buffer
	if err := htmlTemplate.Execute(&html, m); err != nil {
		return "", "", err
	}
	if err := plainTemplate.Execute(&plain, m); err != nil {
		return "", "", err
	}
	return html.String(), plain.String(), nil
}

func Verification(link string, change bool) Message {
	m := Message{
		Subject: "Verify your email for Nebla",
		Title:   "Verify your email",
		Body:    "Confirm your email address to finish setting up your Nebla account.",
		Action:  "Verify email address",
		URL:     link,
		Details: []detail{{"Link expires", "In 24 hours"}},
		Note:    "If you didn’t request this email, you can ignore it.",
	}
	if change {
		m.Subject = "Confirm your new email for Nebla"
		m.Title = "Confirm your new email"
		m.Body = "Confirm this address to use it the next time you log in to Nebla. This will sign you out on all devices."
		m.Action = "Confirm new address"
		m.Note = "If you didn’t request this change, ignore this email. Your current address will stay in place."
	}
	return m
}

// ResetLink carries a one-time link; its lifetime is auth.ResetTTL.
func ResetLink(link string) Message {
	return Message{
		Subject: "Reset your Nebla password",
		Title:   "Reset your password",
		Body:    "Choose a new password for your Nebla account.",
		Action:  "Choose a new password",
		URL:     link,
		Details: []detail{{"Link expires", "In one hour"}},
		Note:    "If you didn’t ask for this, ignore this email. Your password hasn’t changed.",
	}
}

// ServerMail is what the server ready email shows; IPv4 and IPv6 are "" when not assigned.
type ServerMail struct {
	Server, IPv4, IPv6, Password, Link string
	// Off is whether the server has to be started before anyone can log in.
	Off bool
}

// ServerReady carries a new server's root password.
func ServerReady(s ServerMail) Message {
	m := Message{
		Subject: "Your server " + s.Server + " is ready",
		Title:   "Your server " + s.Server + " is ready",
		Body:    "Log in with the root password below. You’ll be asked to choose a new one the first time.",
		Details: []detail{{"Server", s.Server}},
		Action:  "Open server",
		URL:     s.Link,
		Note:    "Didn’t get in? Use Reset root password on the server page.",
	}
	if s.Off {
		m.Body = "Start it first, then log in with the root password below. You’ll be asked to choose a new one the first time."
	}
	if s.IPv4 != "" {
		m.Details = append(m.Details, detail{"IPv4", s.IPv4})
	}
	if s.IPv6 != "" {
		m.Details = append(m.Details, detail{"IPv6", s.IPv6})
	}
	m.Details = append(m.Details, detail{"User", "root"}, detail{"Password", s.Password})
	return m
}

// TestEmail is sent from the admin settings to prove outgoing email works.
func TestEmail() Message {
	return Message{
		Subject: "Nebla test email",
		Title:   "Nebla test email",
		Body:    "Outgoing email from your Nebla panel works.",
	}
}

func Welcome(base string) Message {
	return Message{
		Subject: "Welcome to Nebla",
		Title:   "Welcome to Nebla",
		Body:    "Your account is ready. Open the panel to see your projects or set up a passkey for your next login.",
		Action:  "Open Nebla",
		URL:     base + "/",
		Note:    "If you didn’t create this account, contact your panel administrator.",
	}
}

func roleLabel(role string) string {
	return map[string]string{"owner": "Owner", "admin": "Admin", "member": "Member", "read_only": "Read-only"}[role]
}

func Invitation(link, project, role, expires string) Message {
	project = strings.Join(strings.Fields(project), " ")
	return Message{
		Subject: "You're invited to " + project + " on Nebla",
		Title:   "Join " + project,
		Body:    "You’ve been invited to a project on Nebla. Open the invitation to review it and join with this email address.",
		Details: []detail{{"Your role", roleLabel(role)}, {"Expires", expires}},
		Action:  "Review invitation",
		URL:     link,
		Note:    "If you weren’t expecting this invitation, you can ignore it.",
	}
}

func RoleChanged(link, project, role string) Message {
	return Message{
		Subject: "Your project role changed on Nebla",
		Title:   "Your project role changed",
		Body:    "Your new permissions are in effect. Contact a project owner if you have questions.",
		Details: []detail{{"Project", project}, {"New role", roleLabel(role)}},
		Action:  "Open project",
		URL:     link,
	}
}

func AccessRemoved(project string) Message {
	return Message{
		Subject: "Your project access ended on Nebla",
		Title:   "Project access removed",
		Body:    "You no longer have access to this project. Nebla revoked any API tokens you created for it.",
		Details: []detail{{"Project", project}},
		Note:    "If you still need access, ask a project owner for a new invitation.",
	}
}

func WebhookPaused(link, name, host string) Message {
	return Message{
		Subject: "A webhook was paused on Nebla",
		Title:   "Webhook paused",
		Body:    "Nebla couldn’t deliver anything to this webhook for 3 days, so it was paused. Events that happen while it’s paused aren’t sent later. Once the receiver works again, resume the webhook.",
		Details: []detail{{"Webhook", name}, {"Address", host}},
		Action:  "Open webhooks",
		URL:     link,
	}
}

// AlertLine is one server, node or storage in an alert email: "web-1", "97%" and maybe "/var".
type AlertLine struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Detail string `json:"detail,omitempty"`
}

type AlertMail struct {
	Kind                 string // "triggered", "recovered" or "reminder"
	Alert, Project, Link string // Project is "" for the panel's own alerts
	What, Limit          string // "CPU", "90%"
	Lasting              string // "10 minutes", or "" when it triggers at once
	Noun                 string // "server", "node" or "storage"
	Lines                []AlertLine
	More                 int // how many more there are than Lines
}

func Alert(a AlertMail) Message {
	flat := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	count := len(a.Lines) + a.More
	who := strconv.Itoa(count) + " " + a.Noun + "s"
	if count == 1 {
		who = flat(a.Lines[0].Name)
	}
	where := " on " + who
	if a.Project != "" {
		where += " in " + flat(a.Project)
	}
	m := Message{
		Title:  a.What + " above " + a.Limit,
		Action: "View alerts",
		URL:    a.Link,
		Note:   "You get this because you’re on the alert “" + flat(a.Alert) + "”.",
	}
	m.Subject = who + ": " + m.Title
	switch {
	case a.Kind == "recovered":
		m.Subject, m.Title = "Recovered: "+m.Subject, "Recovered: "+m.Title
		m.Body = a.What + " is back under " + a.Limit + where + "."
	case a.Kind == "reminder":
		m.Subject, m.Title = "Still active: "+m.Subject, "Still active: "+m.Title
		m.Body = a.What + " is still above " + a.Limit + where + "."
	case a.Lasting != "":
		m.Body = a.What + " has been above " + a.Limit + " for " + a.Lasting + where + "."
	default:
		m.Body = a.What + " went above " + a.Limit + where + "."
	}
	for _, l := range a.Lines {
		v := l.Value
		if l.Detail != "" {
			v += " on " + l.Detail
		}
		m.Details = append(m.Details, detail{l.Name, v})
	}
	if a.More > 0 {
		m.More = "and " + strconv.Itoa(a.More) + " more"
	}
	return m
}

type Event struct{ Title, Body string }

var (
	PasswordChanged = Event{"Password changed", "Your Nebla password changed. Use your new password the next time you log in."}
	PasswordReset   = Event{"Password reset by an administrator", "A panel administrator reset your password and signed you out on all devices. Contact them for your new password."}
	EmailChanged    = Event{"Email address changed", "Your Nebla account now uses a different email address. You can no longer log in with this address."}
	TOTPEnabled     = Event{"Two-factor authentication enabled", "When you log in with your password, you’ll also need a code from your authenticator app."}
	TOTPDisabled    = Event{"Two-factor authentication disabled", "Nebla will no longer ask for an authenticator code when you log in with your password."}
	TOTPReset       = Event{"Two-factor authentication reset", "A panel administrator turned off two-factor authentication and signed you out. You can set it up again in your account."}
	PasskeyAdded    = Event{"Passkey added", "A new passkey can now be used to log in to your Nebla account."}
	PasskeyRemoved  = Event{"Passkey removed", "The removed passkey can no longer be used to log in to your Nebla account."}
	PasskeysReset   = Event{"Passkeys removed", "A panel administrator removed all your passkeys and signed you out. Use your password to log in."}
	SSOConnected    = Event{"Single sign-on connected", "You can now log in to your Nebla account with single sign-on."}
	SSODisconnected = Event{"Single sign-on disconnected", "A panel administrator disconnected single sign-on from your account and signed you out."}
)

func Security(event Event, when string) Message {
	return Message{
		Subject: "Nebla account: " + event.Title,
		Title:   event.Title,
		Body:    event.Body,
		Details: []detail{{"When", when}},
		Note:    "Don’t recognise this change? Contact your panel administrator immediately.",
	}
}
