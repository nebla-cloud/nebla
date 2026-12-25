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
	"PostServers":                 {audit.ServerCreate},
	"DeleteServer":                {audit.ServerDelete},
	"PoweronServer":               {audit.ServerStart},
	"PoweroffServer":              {audit.ServerStop},
	"ShutdownServer":              {audit.ServerShutdown},
	"RebootServer":                {audit.ServerReboot},
	"ResetServer":                 {audit.ServerReset},
	"ResetServerPassword":         {audit.ServerResetPassword},
	"EnterServerRescue":           {audit.ServerEnterRescue},
	"ExitServerRescue":            {audit.ServerExitRescue},
	"RebuildServer":               {audit.ServerRebuild},
	"RestoreServerBackup":         {audit.BackupRestore},
	"PostServerBackups":           {audit.BackupCreate},
	"DeleteServerBackup":          {audit.BackupDelete},
	"ChangeServerType":            {audit.ServerChangeType},
	"PostVolumes":                 {audit.VolumeCreate},
	"DeleteVolume":                {audit.VolumeDelete},
	"AttachVolume":                {audit.VolumeAttach},
	"DetachVolume":                {audit.VolumeDetach},
	"ResizeVolume":                {audit.VolumeResize},
	"PostSnapshots":               {audit.SnapshotCreate, audit.SnapshotImport},
	"DeleteSnapshot":              {audit.SnapshotDelete},
	"DeleteFloatingIp":            {audit.FloatingIPDelete},
	"AssignFloatingIp":            {audit.FloatingIPAssign},
	"UnassignFloatingIp":          {audit.FloatingIPUnassign},
	"AttachServerToNetwork":       {audit.ServerAttachNetwork},
	"DetachServerFromNetwork":     {audit.ServerDetachNetwork},
	"AssignPrimaryIp":             {audit.PrimaryIPAssign},
	"UnassignPrimaryIp":           {audit.PrimaryIPUnassign},
	"PostSshKeys":                 {audit.SSHKeyCreate},
	"PutSshKey":                   {audit.SSHKeyUpdate},
	"DeleteSshKey":                {audit.SSHKeyDelete},
	"PostFirewalls":               {audit.FirewallCreate},
	"PutFirewall":                 {audit.FirewallUpdate},
	"DeleteFirewall":              {audit.FirewallDelete},
	"SetFirewallRules":            {audit.FirewallSetRules},
	"ApplyFirewallToResources":    {audit.FirewallApply},
	"RemoveFirewallFromResources": {audit.FirewallRemove},
	"PutServer":                   {audit.ServerUpdate},
	"RequestServerConsole":        {audit.ServerConsoleOpen},
	"PutVolume":                   {audit.VolumeUpdate},
	"PutSnapshot":                 {audit.SnapshotUpdate},
	"PostFloatingIps":             {audit.FloatingIPCreate, audit.FloatingIPAssign},
	"PutFloatingIp":               {audit.FloatingIPUpdate},
	"PostNetworks":                {audit.NetworkCreate},
	"PutNetwork":                  {audit.NetworkUpdate},
	"DeleteNetwork":               {audit.NetworkDelete},
	"PostPrimaryIps":              {audit.PrimaryIPCreate},
	"PutPrimaryIp":                {audit.PrimaryIPUpdate},
	"DeletePrimaryIp":             {audit.PrimaryIPDelete},
	"PostProjects":                {audit.ProjectCreate},
	"PutProject":                  {audit.ProjectUpdate},
	"DeleteProject":               {audit.ProjectDelete},
	"DeleteAdminProject":          {audit.ProjectDelete},
	"PutAdminProjectQuota":        {audit.ProjectQuotaUpdate},
	"PutProjectMember":            {audit.MemberUpdate},
	"DeleteProjectMember":         {audit.MemberRemove},
	"PostProjectInvites":          {audit.InviteCreate},
	"DeleteProjectInvite":         {audit.InviteRevoke},
	"PostProjectTokens":           {audit.APITokenCreate},
	"DeleteProjectToken":          {audit.APITokenDelete},
	"PostSetup":                   {audit.UserCreate},
	"PostSignup":                  {audit.UserCreate, audit.SessionLogin},
	"PostVerifyEmail":             {audit.UserEmailVerify},
	"PostAuthPasswordReset":       {audit.UserPasswordReset},
	"PostAuthLogin":               {audit.SessionLogin},
	"PostAuthLogout":              {audit.SessionLogout},
	"PostAuthTotpVerify":          {audit.UserTOTPEnable},
	"PostAuthTotpDisable":         {audit.UserTOTPDisable},
	"PutMe":                       {audit.UserUpdate},
	"PostMePassword":              {audit.UserPasswordChange},
	"PostAuthPasskeyFinish":       {audit.SessionLogin},
	"PostAuthSsoConnect":          {audit.UserSSOConnect, audit.SessionLogin},
	"PostMePasskeysFinish":        {audit.PasskeyCreate},
	"PutMePasskey":                {audit.PasskeyUpdate},
	"DeleteMePasskey":             {audit.PasskeyDelete},
	"PostAdminUsers":              {audit.UserCreate},
	"PutAdminUser":                {audit.UserUpdate},
	"DeleteAdminUser":             {audit.UserDelete, audit.MemberAdd, audit.MemberUpdate, audit.MemberRemove},
	"PostAdminUserPassword":       {audit.UserPasswordReset},
	"DeleteAdminUserTotp":         {audit.UserTOTPDisable},
	"DeleteAdminUserPasskeys":     {audit.PasskeyDelete},
	"DeleteAdminUserSso":          {audit.UserSSODisconnect},
	"PostInviteAccept":            {audit.InviteAccept, audit.UserCreate, audit.SessionLogin},
}

// auditExempt operations record nothing, for the reason given.
var auditExempt = map[string]string{
	"DeleteSnapshotUpload":              "the import it stops is recorded as failed",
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
	"PutAdminSettings":                  true,
	"PutAdminSettingsEmail":             true,
	"DeleteAdminSettingsEmail":          true,
	"PutAdminSettingsSso":               true,
	"DeleteAdminSettingsSso":            true,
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
}
