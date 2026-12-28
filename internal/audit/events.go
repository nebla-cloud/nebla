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
package audit

import "slices"

// Event names a change as <resource>.<verb>. Names are public: exports carry them, so never rename one.
type Event string

const (
	ServerCreate        Event = "server.create"
	ServerUpdate        Event = "server.update"
	ServerDelete        Event = "server.delete"
	ServerRebuild       Event = "server.rebuild"
	ServerChangeType    Event = "server.change_type"
	ServerStart         Event = "server.start"
	ServerStop          Event = "server.stop"
	ServerShutdown      Event = "server.shutdown"
	ServerReboot        Event = "server.reboot"
	ServerReset         Event = "server.reset"
	ServerResetPassword Event = "server.reset_password"
	ServerEnterRescue   Event = "server.enter_rescue"
	ServerExitRescue    Event = "server.exit_rescue"
	ServerAttachNetwork Event = "server.attach_network"
	ServerDetachNetwork Event = "server.detach_network"
	ServerSyncFirewalls Event = "server.sync_firewalls"
	ServerConsoleOpen   Event = "server.console_open"
	ServerMove          Event = "server.move" // never says where to

	VolumeCreate Event = "volume.create"
	VolumeUpdate Event = "volume.update"
	VolumeDelete Event = "volume.delete"
	VolumeAttach Event = "volume.attach"
	VolumeDetach Event = "volume.detach"
	VolumeResize Event = "volume.resize"

	SnapshotCreate Event = "snapshot.create"
	SnapshotImport Event = "snapshot.import"
	SnapshotUpdate Event = "snapshot.update"
	SnapshotDelete Event = "snapshot.delete"
	// SnapshotCancelUpload stops an image upload, which also fails its import.
	SnapshotCancelUpload Event = "snapshot.cancel_upload"

	BackupCreate  Event = "backup.create"
	BackupRestore Event = "backup.restore"
	BackupDelete  Event = "backup.delete"

	FloatingIPCreate   Event = "floating_ip.create"
	FloatingIPUpdate   Event = "floating_ip.update"
	FloatingIPDelete   Event = "floating_ip.delete"
	FloatingIPAssign   Event = "floating_ip.assign"
	FloatingIPUnassign Event = "floating_ip.unassign"

	PrimaryIPCreate   Event = "primary_ip.create"
	PrimaryIPUpdate   Event = "primary_ip.update"
	PrimaryIPDelete   Event = "primary_ip.delete"
	PrimaryIPAssign   Event = "primary_ip.assign"
	PrimaryIPUnassign Event = "primary_ip.unassign"

	NetworkCreate Event = "network.create"
	NetworkUpdate Event = "network.update"
	NetworkDelete Event = "network.delete"

	PlacementGroupCreate Event = "placement_group.create"
	PlacementGroupUpdate Event = "placement_group.update"
	PlacementGroupDelete Event = "placement_group.delete"

	FirewallCreate   Event = "firewall.create"
	FirewallUpdate   Event = "firewall.update"
	FirewallDelete   Event = "firewall.delete"
	FirewallSetRules Event = "firewall.set_rules"
	FirewallApply    Event = "firewall.apply"
	FirewallRemove   Event = "firewall.remove"

	SSHKeyCreate Event = "ssh_key.create"
	SSHKeyUpdate Event = "ssh_key.update"
	SSHKeyDelete Event = "ssh_key.delete"

	APITokenCreate Event = "api_token.create"
	APITokenDelete Event = "api_token.delete"

	ProjectCreate      Event = "project.create"
	ProjectUpdate      Event = "project.update"
	ProjectDelete      Event = "project.delete"
	ProjectQuotaUpdate Event = "project.quota_update"

	MemberAdd    Event = "member.add"
	MemberUpdate Event = "member.update"
	MemberRemove Event = "member.remove"

	InviteCreate Event = "invite.create"
	InviteRevoke Event = "invite.revoke"
	InviteAccept Event = "invite.accept"

	AlertCreate Event = "alert.create"
	AlertUpdate Event = "alert.update" // also pausing and resuming
	AlertDelete Event = "alert.delete"

	WebhookCreate       Event = "webhook.create"
	WebhookUpdate       Event = "webhook.update" // also pausing and resuming
	WebhookDelete       Event = "webhook.delete"
	WebhookRotateSecret Event = "webhook.rotate_secret"
	WebhookTest         Event = "webhook.test"

	SessionLogin  Event = "session.login"
	SessionLogout Event = "session.logout"

	UserCreate         Event = "user.create"
	UserUpdate         Event = "user.update"
	UserDelete         Event = "user.delete"
	UserPasswordChange Event = "user.password_change"
	UserPasswordReset  Event = "user.password_reset"
	UserTOTPEnable     Event = "user.totp_enable"
	UserTOTPDisable    Event = "user.totp_disable"
	UserEmailVerify    Event = "user.email_verify"
	UserSSOConnect     Event = "user.sso_connect"
	UserSSODisconnect  Event = "user.sso_disconnect"

	PasskeyCreate Event = "passkey.create"
	PasskeyUpdate Event = "passkey.update"
	PasskeyDelete Event = "passkey.delete"

	SettingsUpdate      Event = "settings.update"
	EmailSettingsUpdate Event = "email_settings.update"
	EmailSettingsDelete Event = "email_settings.delete"
	SSOSettingsUpdate   Event = "sso_settings.update"
	SSOSettingsDelete   Event = "sso_settings.delete"

	LocationCreate    Event = "location.create"
	LocationUpdate    Event = "location.update"
	LocationDelete    Event = "location.delete"
	LocationSyncNodes Event = "location.sync_nodes"
	NodeUpdate        Event = "node.update"
	NodeMoveServer    Event = "node.move_server" // the panel's side of server.move, with both nodes
	NodeEmpty         Event = "node.empty"       // started, and again when it ends
	NodeEmptyStop     Event = "node.empty_stop"

	LocationEnrollmentCreate      Event = "location_enrollment.create"
	LocationEnrollmentDelete      Event = "location_enrollment.delete"
	LocationEnrollmentTokenCreate Event = "location_enrollment.token_create"
	LocationEnrollmentFinish      Event = "location_enrollment.finish"

	ServerTypeCreate Event = "server_type.create"
	ServerTypeUpdate Event = "server_type.update"
	ServerTypeDelete Event = "server_type.delete"

	ImageCreate Event = "image.create"
	ImageUpdate Event = "image.update"
	ImageDelete Event = "image.delete"

	OSTemplateEnable  Event = "os_template.enable"
	OSTemplateRefresh Event = "os_template.refresh"
	OSTemplateDisable Event = "os_template.disable"
	OSTemplateCheck   Event = "os_catalog.check"

	IPPoolCreate Event = "ip_pool.create"
	IPPoolUpdate Event = "ip_pool.update"
	IPPoolDelete Event = "ip_pool.delete"

	ActionRun      Event = "action.run" // a background action with no event of its own
	AuditLogExport Event = "audit_log.export"
)

var events = []Event{
	ServerCreate, ServerUpdate, ServerDelete, ServerRebuild, ServerChangeType, ServerStart, ServerStop, ServerShutdown, ServerReboot, ServerReset, ServerResetPassword, ServerEnterRescue, ServerExitRescue, ServerAttachNetwork, ServerDetachNetwork, ServerSyncFirewalls, ServerConsoleOpen, ServerMove,
	VolumeCreate, VolumeUpdate, VolumeDelete, VolumeAttach, VolumeDetach, VolumeResize,
	SnapshotCreate, SnapshotImport, SnapshotUpdate, SnapshotDelete, SnapshotCancelUpload,
	BackupCreate, BackupRestore, BackupDelete,
	FloatingIPCreate, FloatingIPUpdate, FloatingIPDelete, FloatingIPAssign, FloatingIPUnassign,
	PrimaryIPCreate, PrimaryIPUpdate, PrimaryIPDelete, PrimaryIPAssign, PrimaryIPUnassign,
	NetworkCreate, NetworkUpdate, NetworkDelete,
	PlacementGroupCreate, PlacementGroupUpdate, PlacementGroupDelete,
	FirewallCreate, FirewallUpdate, FirewallDelete, FirewallSetRules, FirewallApply, FirewallRemove,
	SSHKeyCreate, SSHKeyUpdate, SSHKeyDelete,
	APITokenCreate, APITokenDelete,
	ProjectCreate, ProjectUpdate, ProjectDelete, ProjectQuotaUpdate,
	MemberAdd, MemberUpdate, MemberRemove,
	InviteCreate, InviteRevoke, InviteAccept,
	AlertCreate, AlertUpdate, AlertDelete,
	WebhookCreate, WebhookUpdate, WebhookDelete, WebhookRotateSecret, WebhookTest,
	SessionLogin, SessionLogout,
	UserCreate, UserUpdate, UserDelete, UserPasswordChange, UserPasswordReset, UserTOTPEnable, UserTOTPDisable, UserEmailVerify, UserSSOConnect, UserSSODisconnect,
	PasskeyCreate, PasskeyUpdate, PasskeyDelete,
	SettingsUpdate, EmailSettingsUpdate, EmailSettingsDelete, SSOSettingsUpdate, SSOSettingsDelete,
	LocationCreate, LocationUpdate, LocationDelete, LocationSyncNodes, NodeUpdate, NodeMoveServer, NodeEmpty, NodeEmptyStop,
	LocationEnrollmentCreate, LocationEnrollmentDelete, LocationEnrollmentTokenCreate, LocationEnrollmentFinish,
	ServerTypeCreate, ServerTypeUpdate, ServerTypeDelete,
	ImageCreate, ImageUpdate, ImageDelete,
	OSTemplateEnable, OSTemplateRefresh, OSTemplateDisable, OSTemplateCheck,
	IPPoolCreate, IPPoolUpdate, IPPoolDelete,
	ActionRun, AuditLogExport,
}

// Events lists every event.
func Events() []Event { return slices.Clone(events) }
