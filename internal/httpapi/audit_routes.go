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

package httpapi

import "github.com/nebla-cloud/nebla/internal/audit"

// Every operation that isn't a GET is in exactly one of these maps; TestEveryMutatingRouteIsAudited checks it.

// auditedOps are the events each operation can record.
var auditedOps = map[string][]audit.Event{
	"PostServers":             {audit.ServerCreate},
	"DeleteServer":            {audit.ServerDelete},
	"PoweronServer":           {audit.ServerStart},
	"PoweroffServer":          {audit.ServerStop},
	"ShutdownServer":          {audit.ServerShutdown},
	"RebootServer":            {audit.ServerReboot},
	"ResetServer":             {audit.ServerReset},
	"ResetServerPassword":     {audit.ServerResetPassword},
	"EnterServerRescue":       {audit.ServerEnterRescue},
	"ExitServerRescue":        {audit.ServerExitRescue},
	"RebuildServer":           {audit.ServerRebuild},
	"RestoreServerBackup":     {audit.BackupRestore},
	"PostServerBackups":       {audit.BackupCreate},
	"DeleteServerBackup":      {audit.BackupDelete},
	"ChangeServerType":        {audit.ServerChangeType},
	"PostVolumes":             {audit.VolumeCreate},
	"DeleteVolume":            {audit.VolumeDelete},
	"AttachVolume":            {audit.VolumeAttach},
	"DetachVolume":            {audit.VolumeDetach},
	"ResizeVolume":            {audit.VolumeResize},
	"PostSnapshots":           {audit.SnapshotCreate, audit.SnapshotImport},
	"DeleteSnapshot":          {audit.SnapshotDelete},
	"DeleteFloatingIp":        {audit.FloatingIPDelete},
	"AssignFloatingIp":        {audit.FloatingIPAssign},
	"UnassignFloatingIp":      {audit.FloatingIPUnassign},
	"AttachServerToNetwork":   {audit.ServerAttachNetwork},
	"DetachServerFromNetwork": {audit.ServerDetachNetwork},
	"AssignPrimaryIp":         {audit.PrimaryIPAssign},
	"UnassignPrimaryIp":       {audit.PrimaryIPUnassign},
}

// auditExempt operations record nothing, for the reason given.
var auditExempt = map[string]string{
	"PostRequestVerification":           "sends an email and changes nothing yet",
	"PostAuthPasswordForgot":            "sends an email; setting the new password is recorded",
	"PostAuthTotpEnroll":                "two-factor is off until the first code is verified",
	"PostAuthPasskeyBegin":              "nothing changes until the sign-in is finished",
	"PostMePasskeysBegin":               "nothing changes until the passkey is finished",
	"PostAdminSettingsEmailTest":        "sends a test email and changes nothing",
	"PostEnrollReport":                  "progress reported by the setup script",
	"PostAdminLocationEnrollmentReport": "progress pasted from the setup script",
	"PutSnapshotUpload":                 "one part of an upload; creating the snapshot is recorded",
}

// auditPending operations don't record yet.
var auditPending = map[string]bool{
	"PostSetup":                         true,
	"PostSignup":                        true,
	"PostVerifyEmail":                   true,
	"PostAuthPasswordReset":             true,
	"PostAuthLogin":                     true,
	"PostAuthLogout":                    true,
	"PostAuthTotpVerify":                true,
	"PostAuthTotpDisable":               true,
	"PutMe":                             true,
	"PostMePassword":                    true,
	"PostAuthPasskeyFinish":             true,
	"PostAuthSsoConnect":                true,
	"PostMePasskeysFinish":              true,
	"PutMePasskey":                      true,
	"DeleteMePasskey":                   true,
	"PutAdminSettings":                  true,
	"PutAdminSettingsEmail":             true,
	"DeleteAdminSettingsEmail":          true,
	"PutAdminSettingsSso":               true,
	"DeleteAdminSettingsSso":            true,
	"PostAdminUsers":                    true,
	"PutAdminUser":                      true,
	"DeleteAdminUser":                   true,
	"PostAdminUserPassword":             true,
	"DeleteAdminUserTotp":               true,
	"DeleteAdminUserPasskeys":           true,
	"DeleteAdminUserSso":                true,
	"DeleteAdminProject":                true,
	"PutAdminProjectQuota":              true,
	"PostProjects":                      true,
	"PutProject":                        true,
	"DeleteProject":                     true,
	"PutProjectMember":                  true,
	"DeleteProjectMember":               true,
	"PostProjectInvites":                true,
	"DeleteProjectInvite":               true,
	"PostInviteAccept":                  true,
	"PostProjectTokens":                 true,
	"DeleteProjectToken":                true,
	"PostAdminLocations":                true,
	"PutAdminLocation":                  true,
	"DeleteAdminLocation":               true,
	"PostAdminLocationSyncNodes":        true,
	"PutAdminLocationNode":              true,
	"PostAdminLocationEnrollments":      true,
	"DeleteAdminLocationEnrollment":     true,
	"PostAdminLocationEnrollmentToken":  true,
	"PostAdminLocationEnrollmentFinish": true,
	"PostAdminServerTypes":              true,
	"PutAdminServerType":                true,
	"DeleteAdminServerType":             true,
	"PostAdminImages":                   true,
	"PutAdminImage":                     true,
	"DeleteAdminImage":                  true,
	"PostAdminCatalogEnable":            true,
	"PostAdminCatalogRefresh":           true,
	"PostAdminCatalogDisable":           true,
	"PostAdminIpPools":                  true,
	"PutAdminIpPool":                    true,
	"DeleteAdminIpPool":                 true,
	"PostSshKeys":                       true,
	"PutSshKey":                         true,
	"DeleteSshKey":                      true,
	"PostFirewalls":                     true,
	"PutFirewall":                       true,
	"DeleteFirewall":                    true,
	"SetFirewallRules":                  true,
	"ApplyFirewallToResources":          true,
	"RemoveFirewallFromResources":       true,
	"PutServer":                         true,
	"RequestServerConsole":              true,
	"PutVolume":                         true,
	"PutSnapshot":                       true,
	"DeleteSnapshotUpload":              true,
	"PostFloatingIps":                   true,
	"PutFloatingIp":                     true,
	"PostNetworks":                      true,
	"PutNetwork":                        true,
	"DeleteNetwork":                     true,
	"PostPrimaryIps":                    true,
	"PutPrimaryIp":                      true,
	"DeletePrimaryIp":                   true,
}
