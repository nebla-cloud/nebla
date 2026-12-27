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

package actions

import "strings"

// Codes are the stable failure kinds members and the UI see.
const (
	CodeFailed        = "failed"
	CodeTimedOut      = "timed_out"
	CodeUnreachable   = "unreachable"
	CodeServerMissing = "server_missing"
	CodeServerGone    = "server_gone"
	CodeOrphaned      = "orphaned"
	// CodeFirewallUnenforced means the location's datacenter firewall is off, so rules would be ignored.
	CodeFirewallUnenforced = "firewall_unenforced"
	// CodePowerOffRequired means the change needs the server powered off first.
	CodePowerOffRequired = "power_off_required"
	// CodeReleasePending means the address is still being released from its previous server.
	CodeReleasePending = "release_pending"
	// CodeShutdownTimeout means a clean shutdown didn't finish in time and a forced stop wasn't allowed.
	CodeShutdownTimeout = "shutdown_timeout"
	// CodeAgentDisabled means the guest agent option was off; it is on now but needs a power cycle.
	CodeAgentDisabled = "agent_disabled"
	// CodeAgentUnavailable means the agent option is on but the agent doesn't answer.
	CodeAgentUnavailable = "agent_unavailable"
	// CodeAgentForbidden means the location's token may not set guest passwords.
	CodeAgentForbidden = "agent_forbidden"
	// CodeUnsupportedOS means the guest is Windows.
	CodeUnsupportedOS = "unsupported_os"
	// CodeMoveFailed means the server is still where it was.
	CodeMoveFailed = "move_failed"
	// CodeMoveFailedOff means the server is still where it was, but it ran before and is off now.
	CodeMoveFailedOff = "move_failed_off"
	// CodeMoveNotStarted means the server moved, but is off.
	CodeMoveNotStarted = "move_not_started"
	// The image import kinds.
	CodeDownloadFailed     = "download_failed"
	CodeImageTooLarge      = "image_too_large"
	CodeImageInvalid       = "image_invalid"
	CodeChecksumMismatch   = "checksum_mismatch"
	CodeImportURLForbidden = "import_url_forbidden"
	CodeImportUnavailable  = "import_unavailable"
	CodeQuotaExceeded      = "quota_exceeded"
	// The image upload kinds.
	CodeUploadInterrupted = "upload_interrupted"
	CodeUploadCancelled   = "upload_cancelled"
	CodeUploadFailed      = "upload_failed"
)

var verbs = map[string]string{
	"enter_rescue": "enter rescue mode", "exit_rescue": "exit rescue mode",
	"create_server":        "create the server",
	"delete_server":        "delete the server",
	"rebuild_server":       "rebuild the server",
	"change_server_type":   "change the server type",
	"start_server":         "start the server",
	"stop_server":          "stop the server",
	"shutdown_server":      "shut down the server",
	"reboot_server":        "reboot the server",
	"reset_server":         "reset the server",
	"apply_firewalls":      "apply the firewall rules",
	"create_volume":        "create the volume",
	"attach_volume":        "attach the volume",
	"detach_volume":        "detach the volume",
	"attach_to_network":    "attach the server to the network",
	"detach_from_network":  "detach the server from the network",
	"resize_volume":        "resize the volume",
	"delete_volume":        "delete the volume",
	"assign_floating_ip":   "assign the floating IP",
	"unassign_floating_ip": "unassign the floating IP",
	"delete_floating_ip":   "delete the floating IP",
	"create_backup":        "back up the server",
	"restore_backup":       "restore the backup",
	"delete_backup":        "delete the backup",
	"assign_primary_ip":    "assign the primary IP",
	"unassign_primary_ip":  "unassign the primary IP",
	"create_snapshot":      "take the snapshot",
	"delete_snapshot":      "delete the snapshot",
	"reset_password":       "reset the root password",
	"import_snapshot":      "import the image",
	"move_server":          "move the server",
}

var templates = map[string]string{
	"rescue_media_unavailable": "Rescue media is unavailable. Ask your administrator to check the ISO storage and download permissions.",
	"rescue_recovery_required": "The rescue operation was interrupted. Exit rescue mode to restore boot settings.",
	"rescue_config_conflict":   "The boot configuration changed. Ask your administrator to inspect the server before retrying.",
	"rescue_unsupported":       "Rescue requires Proxmox VE 9.2 or 9.3, a SeaBIOS server with free SATA slots, sufficient memory and no high availability management.",
	CodeFailed:                 "Couldn't %s. Try again, or contact your admin.",
	CodeTimedOut:               "Couldn't %s because it took too long. Try again, or contact your admin.",
	CodeUnreachable:            "Couldn't %s because the server's location can't be reached right now. Try again later.",
	CodeServerMissing:          "Couldn't %s because the server's machine is missing. Contact your admin.",
	CodeServerGone:             "The server no longer exists.",
	CodeOrphaned:               "Couldn't %s because the request was interrupted. Try again.",
	CodeFirewallUnenforced:     "Firewall rules couldn't be enforced at this location; contact the administrator.",
	CodePowerOffRequired:       "Power off the server to %s.",
	CodeReleasePending:         "Couldn't %s because the address is still being released from the previous server. It will finish on its own; try again later.",
	CodeShutdownTimeout:        "The server didn't shut down within 3 minutes, so no snapshot was taken. It's still running. Power it off and try again.",
	CodeAgentDisabled:          "Couldn't %s because the guest agent was off for this server. It's on now. Power the server off and on once, then try again.",
	CodeAgentUnavailable:       "Couldn't %s because the server's guest agent isn't responding. Install and start qemu-guest-agent on the server, then try again.",
	CodeAgentForbidden:         "Couldn't %s because password reset isn't enabled at this server's location. Contact your admin.",
	CodeUnsupportedOS:          "Password reset isn't supported for Windows servers.",
	CodeMoveFailed:             "This server couldn't be moved. Nothing about it has changed.",
	CodeMoveFailedOff:          "This server couldn't be moved, and it is switched off now. Try starting it.",
	CodeMoveNotStarted:         "This server was moved but didn't start. Try starting it.",
	CodeDownloadFailed:         "Couldn't download the image. Check the URL, then try again.",
	CodeImageTooLarge:          "The image is too large for this project's snapshot space.",
	CodeImageInvalid:           "The file isn't a valid disk image in the chosen format.",
	CodeChecksumMismatch:       "The downloaded file doesn't match the checksum you gave.",
	CodeImportURLForbidden:     "The image URL isn't allowed.",
	CodeImportUnavailable:      "Image imports aren't available at this location right now.",
	CodeQuotaExceeded:          "The image doesn't fit in this project's remaining snapshot space.",
	CodeUploadInterrupted:      "The upload stopped before the whole file arrived. Upload the image again.",
	CodeUploadCancelled:        "The upload was cancelled.",
	CodeUploadFailed:           "Couldn't store the uploaded image. Try uploading it again.",
}

// ValidCode reports whether code is one of the Code* kinds.
func ValidCode(code string) bool {
	_, ok := templates[code]
	return ok
}

// normalizeCode maps unknown and legacy codes to CodeFailed.
func normalizeCode(code string) string {
	if _, ok := templates[code]; ok {
		return code
	}
	return CodeFailed
}

// Message is the member-facing text for a failed command; it never includes stored detail.
func Message(command, code string) string {
	if (command == "enter_rescue" || command == "exit_rescue") && code == CodeShutdownTimeout {
		return "The server did not shut down. Power it off or explicitly allow a forced stop."
	}
	verb, ok := verbs[command]
	if !ok {
		verb = "complete the action"
	}
	return strings.Replace(templates[normalizeCode(code)], "%s", verb, 1)
}
