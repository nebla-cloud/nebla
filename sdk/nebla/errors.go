// Copyright (C) 2026 The Nebla contributors
// SPDX-License-Identifier: Apache-2.0

package nebla

import (
	"errors"
	"fmt"
)

// ErrorCode is the machine-readable code of an API error.
type ErrorCode string

// Error codes the API emits.
const (
	CodeAlreadyMember              ErrorCode = "already_member"
	CodeAlreadySetup               ErrorCode = "already_setup"
	CodeAppNotSupported            ErrorCode = "app_not_supported"
	CodeBackupBusy                 ErrorCode = "backup_busy"
	CodeBackupInProgress           ErrorCode = "backup_in_progress"
	CodeBackupNotFound             ErrorCode = "backup_not_found"
	CodeBackupsDisabled            ErrorCode = "backups_disabled"
	CodeBackupsUnavailable         ErrorCode = "backups_unavailable"
	CodeCatalogManaged             ErrorCode = "catalog_managed"
	CodeCatalogRetired             ErrorCode = "catalog_retired"
	CodeCatalogUnavailable         ErrorCode = "catalog_unavailable"
	CodeChecksumMismatch           ErrorCode = "checksum_mismatch"
	CodeConflict                   ErrorCode = "conflict"
	CodeDiskShrinkNotAllowed       ErrorCode = "disk_shrink_not_allowed"
	CodeDownloadFailed             ErrorCode = "download_failed"
	CodeEmailDomainNotAllowed      ErrorCode = "email_domain_not_allowed"
	CodeEmailTaken                 ErrorCode = "email_taken"
	CodeEmailVerificationRequired  ErrorCode = "email_verification_required"
	CodeEnrollmentExpired          ErrorCode = "enrollment_expired"
	CodeEnrollmentInvalid          ErrorCode = "enrollment_invalid"
	CodeEnrollmentState            ErrorCode = "enrollment_state"
	CodeEnrollmentUsed             ErrorCode = "enrollment_used"
	CodeEmptyBlocked               ErrorCode = "empty_blocked"
	CodeEmptyRunning               ErrorCode = "empty_running"
	CodeFingerprintMismatch        ErrorCode = "fingerprint_mismatch"
	CodeFloatingIPsAttached        ErrorCode = "floating_ips_attached"
	CodeForbidden                  ErrorCode = "forbidden"
	CodeInternalError              ErrorCode = "internal_error"
	CodeInvalidCode                ErrorCode = "invalid_code"
	CodeInvalidCredentials         ErrorCode = "invalid_credentials"
	CodeInvalidInput               ErrorCode = "invalid_input"
	CodeInvalidReport              ErrorCode = "invalid_report"
	CodeInvalidResetToken          ErrorCode = "invalid_reset_token"
	CodeInviteEmailMismatch        ErrorCode = "invite_email_mismatch"
	CodeIPInUse                    ErrorCode = "ip_in_use"
	CodeIPPoolExhausted            ErrorCode = "ip_pool_exhausted"
	CodeImageInvalid               ErrorCode = "image_invalid"
	CodeImageTooLarge              ErrorCode = "image_too_large"
	CodeImportDisabled             ErrorCode = "import_disabled"
	CodeImportUnavailable          ErrorCode = "import_unavailable"
	CodeImportURLForbidden         ErrorCode = "import_url_forbidden"
	CodeLastAdmin                  ErrorCode = "last_admin"
	CodeLastOwner                  ErrorCode = "last_owner"
	CodeLimitExceeded              ErrorCode = "limit_exceeded"
	CodeLocationInUse              ErrorCode = "location_in_use"
	CodeLocked                     ErrorCode = "locked"
	CodeLoginRequired              ErrorCode = "login_required"
	CodeMailFailed                 ErrorCode = "mail_failed"
	CodeMoveBlocked                ErrorCode = "move_blocked"
	CodeMoveChoiceNeeded           ErrorCode = "move_choice_needed"
	CodeMoveFailed                 ErrorCode = "move_failed"
	CodeMoveFailedOff              ErrorCode = "move_failed_off"
	CodeMoveNotStarted             ErrorCode = "move_not_started"
	CodeMoveOverrideNeeded         ErrorCode = "move_override_needed"
	CodeMoveTargetUnavailable      ErrorCode = "move_target_unavailable"
	CodeNameTaken                  ErrorCode = "name_taken"
	CodeNoPrivateNetworksAvailable ErrorCode = "no_private_networks_available"
	CodeNotFound                   ErrorCode = "not_found"
	CodePasskeyExists              ErrorCode = "passkey_exists"
	CodePasskeyFailed              ErrorCode = "passkey_failed"
	CodePasskeyInvalid             ErrorCode = "passkey_invalid"
	CodePasskeyLimit               ErrorCode = "passkey_limit"
	CodePasswordRequired           ErrorCode = "password_required"
	CodePlacementGroupConflict     ErrorCode = "placement_group_conflict"
	CodePlacementGroupFull         ErrorCode = "placement_group_full"
	CodePoolInUse                  ErrorCode = "pool_in_use"
	CodePoolOverlap                ErrorCode = "pool_overlap"
	CodeProjectNotEmpty            ErrorCode = "project_not_empty"
	CodeInvalidServerState         ErrorCode = "invalid_server_state"
	CodeRescueActive               ErrorCode = "rescue_active"
	CodeRescueInactive             ErrorCode = "rescue_inactive"
	CodeRescueRecoveryRequired     ErrorCode = "rescue_recovery_required"
	CodeRescueConfigConflict       ErrorCode = "rescue_config_conflict"
	CodeRescueUnsupported          ErrorCode = "rescue_unsupported"
	CodeRescueMediaUnavailable     ErrorCode = "rescue_media_unavailable"
	CodeProtected                  ErrorCode = "protected"
	CodePVEUnreachable             ErrorCode = "pve_unreachable"
	CodeQuotaExceeded              ErrorCode = "quota_exceeded"
	CodeRateLimitExceeded          ErrorCode = "rate_limit_exceeded"
	CodeRateLimited                ErrorCode = "rate_limited"
	CodeResourceInUse              ErrorCode = "resource_in_use"
	CodeResourceUnavailable        ErrorCode = "resource_unavailable"
	CodeSecretRequired             ErrorCode = "secret_required"
	CodeSSOAccountMismatch         ErrorCode = "sso_account_mismatch"
	CodeSSOAlreadyConnected        ErrorCode = "sso_already_connected"
	CodeSSOCancelled               ErrorCode = "sso_cancelled"
	CodeSSOEmailMissing            ErrorCode = "sso_email_missing"
	CodeSSOEmailUnverified         ErrorCode = "sso_email_unverified"
	CodeSSOExpired                 ErrorCode = "sso_expired"
	CodeSSOFailed                  ErrorCode = "sso_failed"
	CodeSSONoAccount               ErrorCode = "sso_no_account"
	CodeSSONotTested               ErrorCode = "sso_not_tested"
	CodeSSOProviderFailed          ErrorCode = "sso_provider_failed"
	CodeSSORequired                ErrorCode = "sso_required"
	CodeSSOUnavailable             ErrorCode = "sso_unavailable"
	CodeSelfAdminAction            ErrorCode = "self_admin_action"
	CodeServerChanged              ErrorCode = "server_changed"
	CodeServerHasIP                ErrorCode = "server_has_ip"
	CodeServerMissing              ErrorCode = "server_missing"
	CodeServerNotReady             ErrorCode = "server_not_ready"
	CodeServerNotRunning           ErrorCode = "server_not_running"
	CodeServerNotStopped           ErrorCode = "server_not_stopped"
	CodeServiceUnavailable         ErrorCode = "service_unavailable"
	CodeSnapshotInUse              ErrorCode = "snapshot_in_use"
	CodeSnapshotNotReady           ErrorCode = "snapshot_not_ready"
	CodeSnapshotServerMismatch     ErrorCode = "snapshot_server_mismatch"
	CodeSnapshotTooLarge           ErrorCode = "snapshot_too_large"
	CodeSnapshotsUnavailable       ErrorCode = "snapshots_unavailable"
	CodeSoleOwner                  ErrorCode = "sole_owner"
	CodeTemplateNotFound           ErrorCode = "template_not_found"
	CodeTemplateNotShared          ErrorCode = "template_not_shared"
	CodeTOTPAlreadyEnabled         ErrorCode = "totp_already_enabled"
	CodeTOTPNotEnrolled            ErrorCode = "totp_not_enrolled"
	CodeTOTPRequired               ErrorCode = "totp_required"
	CodeTwoFactorRequired          ErrorCode = "two_factor_required"
	CodeTwoFactorSetupRequired     ErrorCode = "two_factor_setup_required"
	CodeUnauthorized               ErrorCode = "unauthorized"
	CodeUniquenessError            ErrorCode = "uniqueness_error"
	CodeVolumeAttached             ErrorCode = "volume_attached"
	CodeVolumeLimit                ErrorCode = "volume_limit"
	CodeVolumeNotAttached          ErrorCode = "volume_not_attached"
	CodeVolumeNotReady             ErrorCode = "volume_not_ready"
	CodeVolumeServerMismatch       ErrorCode = "volume_server_mismatch"
	CodeVolumeShrinkNotAllowed     ErrorCode = "volume_shrink_not_allowed"
	CodeVolumesUnavailable         ErrorCode = "volumes_unavailable"
	CodeAlertLimit                 ErrorCode = "alert_limit"
	CodeAlertNotFound              ErrorCode = "alert_not_found"
	CodeAlertRecipientInvalid      ErrorCode = "alert_recipient_invalid"
	CodeWebhookLimit               ErrorCode = "webhook_limit"
	CodeWebhookNotFound            ErrorCode = "webhook_not_found"
	CodeWebhookPaused              ErrorCode = "webhook_paused"
	CodeWebhookURLInvalid          ErrorCode = "webhook_url_invalid"
	CodeUploadCancelled            ErrorCode = "upload_cancelled"
	CodeUploadClosed               ErrorCode = "upload_closed"
	CodeUploadFailed               ErrorCode = "upload_failed"
	CodeUploadInterrupted          ErrorCode = "upload_interrupted"
	CodeUploadNotReady             ErrorCode = "upload_not_ready"
	CodeUploadOffsetMismatch       ErrorCode = "upload_offset_mismatch"
	CodeUnreachable                ErrorCode = "unreachable"
	CodeTimedOut                   ErrorCode = "timed_out"
	CodeShutdownTimeout            ErrorCode = "shutdown_timeout"
	CodeServerGone                 ErrorCode = "server_gone"
	CodeReleasePending             ErrorCode = "release_pending"
	CodePowerOffRequired           ErrorCode = "power_off_required"
	CodeOrphaned                   ErrorCode = "orphaned"
	CodeFirewallUnenforced         ErrorCode = "firewall_unenforced"
	CodeFailed                     ErrorCode = "failed"
	CodeRequestTooLarge            ErrorCode = "request_too_large"
	CodeMethodNotAllowed           ErrorCode = "method_not_allowed"
	CodeAgentDisabled              ErrorCode = "agent_disabled"
	CodeAgentForbidden             ErrorCode = "agent_forbidden"
	CodeAgentUnavailable           ErrorCode = "agent_unavailable"
	CodeUnsupportedOS              ErrorCode = "unsupported_os"
)

// Sentinels for errors.Is matching on an error code.
var (
	ErrAgentDisabled              = &Error{Code: CodeAgentDisabled}
	ErrAgentForbidden             = &Error{Code: CodeAgentForbidden}
	ErrAgentUnavailable           = &Error{Code: CodeAgentUnavailable}
	ErrUnsupportedOS              = &Error{Code: CodeUnsupportedOS}
	ErrAlreadyMember              = &Error{Code: CodeAlreadyMember}
	ErrAlreadySetup               = &Error{Code: CodeAlreadySetup}
	ErrAppNotSupported            = &Error{Code: CodeAppNotSupported}
	ErrBackupBusy                 = &Error{Code: CodeBackupBusy}
	ErrBackupInProgress           = &Error{Code: CodeBackupInProgress}
	ErrBackupNotFound             = &Error{Code: CodeBackupNotFound}
	ErrBackupsDisabled            = &Error{Code: CodeBackupsDisabled}
	ErrBackupsUnavailable         = &Error{Code: CodeBackupsUnavailable}
	ErrCatalogManaged             = &Error{Code: CodeCatalogManaged}
	ErrCatalogRetired             = &Error{Code: CodeCatalogRetired}
	ErrCatalogUnavailable         = &Error{Code: CodeCatalogUnavailable}
	ErrConflict                   = &Error{Code: CodeConflict}
	ErrDiskShrinkNotAllowed       = &Error{Code: CodeDiskShrinkNotAllowed}
	ErrEmailDomainNotAllowed      = &Error{Code: CodeEmailDomainNotAllowed}
	ErrEmailTaken                 = &Error{Code: CodeEmailTaken}
	ErrEmailVerificationRequired  = &Error{Code: CodeEmailVerificationRequired}
	ErrEnrollmentExpired          = &Error{Code: CodeEnrollmentExpired}
	ErrEnrollmentInvalid          = &Error{Code: CodeEnrollmentInvalid}
	ErrEnrollmentState            = &Error{Code: CodeEnrollmentState}
	ErrEnrollmentUsed             = &Error{Code: CodeEnrollmentUsed}
	ErrEmptyBlocked               = &Error{Code: CodeEmptyBlocked}
	ErrEmptyRunning               = &Error{Code: CodeEmptyRunning}
	ErrFingerprintMismatch        = &Error{Code: CodeFingerprintMismatch}
	ErrFloatingIPsAttached        = &Error{Code: CodeFloatingIPsAttached}
	ErrForbidden                  = &Error{Code: CodeForbidden}
	ErrInternalError              = &Error{Code: CodeInternalError}
	ErrInvalidCode                = &Error{Code: CodeInvalidCode}
	ErrInvalidCredentials         = &Error{Code: CodeInvalidCredentials}
	ErrInvalidInput               = &Error{Code: CodeInvalidInput}
	ErrInvalidReport              = &Error{Code: CodeInvalidReport}
	ErrInvalidResetToken          = &Error{Code: CodeInvalidResetToken}
	ErrInviteEmailMismatch        = &Error{Code: CodeInviteEmailMismatch}
	ErrIPInUse                    = &Error{Code: CodeIPInUse}
	ErrIPPoolExhausted            = &Error{Code: CodeIPPoolExhausted}
	ErrLastAdmin                  = &Error{Code: CodeLastAdmin}
	ErrLastOwner                  = &Error{Code: CodeLastOwner}
	ErrLimitExceeded              = &Error{Code: CodeLimitExceeded}
	ErrLocationInUse              = &Error{Code: CodeLocationInUse}
	ErrLocked                     = &Error{Code: CodeLocked}
	ErrLoginRequired              = &Error{Code: CodeLoginRequired}
	ErrMailFailed                 = &Error{Code: CodeMailFailed}
	ErrMoveBlocked                = &Error{Code: CodeMoveBlocked}
	ErrMoveChoiceNeeded           = &Error{Code: CodeMoveChoiceNeeded}
	ErrMoveFailed                 = &Error{Code: CodeMoveFailed}
	ErrMoveFailedOff              = &Error{Code: CodeMoveFailedOff}
	ErrMoveNotStarted             = &Error{Code: CodeMoveNotStarted}
	ErrMoveOverrideNeeded         = &Error{Code: CodeMoveOverrideNeeded}
	ErrMoveTargetUnavailable      = &Error{Code: CodeMoveTargetUnavailable}
	ErrNameTaken                  = &Error{Code: CodeNameTaken}
	ErrNoPrivateNetworksAvailable = &Error{Code: CodeNoPrivateNetworksAvailable}
	ErrNotFound                   = &Error{Code: CodeNotFound}
	ErrPasskeyExists              = &Error{Code: CodePasskeyExists}
	ErrPasskeyFailed              = &Error{Code: CodePasskeyFailed}
	ErrPasskeyInvalid             = &Error{Code: CodePasskeyInvalid}
	ErrPasskeyLimit               = &Error{Code: CodePasskeyLimit}
	ErrPasswordRequired           = &Error{Code: CodePasswordRequired}
	ErrPlacementGroupConflict     = &Error{Code: CodePlacementGroupConflict}
	ErrPlacementGroupFull         = &Error{Code: CodePlacementGroupFull}
	ErrPoolInUse                  = &Error{Code: CodePoolInUse}
	ErrPoolOverlap                = &Error{Code: CodePoolOverlap}
	ErrProjectNotEmpty            = &Error{Code: CodeProjectNotEmpty}
	ErrInvalidServerState         = &Error{Code: CodeInvalidServerState}
	ErrRescueActive               = &Error{Code: CodeRescueActive}
	ErrRescueInactive             = &Error{Code: CodeRescueInactive}
	ErrRescueRecoveryRequired     = &Error{Code: CodeRescueRecoveryRequired}
	ErrRescueConfigConflict       = &Error{Code: CodeRescueConfigConflict}
	ErrRescueUnsupported          = &Error{Code: CodeRescueUnsupported}
	ErrRescueMediaUnavailable     = &Error{Code: CodeRescueMediaUnavailable}
	ErrProtected                  = &Error{Code: CodeProtected}
	ErrPVEUnreachable             = &Error{Code: CodePVEUnreachable}
	ErrQuotaExceeded              = &Error{Code: CodeQuotaExceeded}
	ErrRateLimitExceeded          = &Error{Code: CodeRateLimitExceeded}
	ErrRateLimited                = &Error{Code: CodeRateLimited}
	ErrResourceInUse              = &Error{Code: CodeResourceInUse}
	ErrResourceUnavailable        = &Error{Code: CodeResourceUnavailable}
	ErrSecretRequired             = &Error{Code: CodeSecretRequired}
	ErrSSOAccountMismatch         = &Error{Code: CodeSSOAccountMismatch}
	ErrSSOAlreadyConnected        = &Error{Code: CodeSSOAlreadyConnected}
	ErrSSOCancelled               = &Error{Code: CodeSSOCancelled}
	ErrSSOEmailMissing            = &Error{Code: CodeSSOEmailMissing}
	ErrSSOEmailUnverified         = &Error{Code: CodeSSOEmailUnverified}
	ErrSSOExpired                 = &Error{Code: CodeSSOExpired}
	ErrSSOFailed                  = &Error{Code: CodeSSOFailed}
	ErrSSONoAccount               = &Error{Code: CodeSSONoAccount}
	ErrSSONotTested               = &Error{Code: CodeSSONotTested}
	ErrSSOProviderFailed          = &Error{Code: CodeSSOProviderFailed}
	ErrSSORequired                = &Error{Code: CodeSSORequired}
	ErrSSOUnavailable             = &Error{Code: CodeSSOUnavailable}
	ErrSelfAdminAction            = &Error{Code: CodeSelfAdminAction}
	ErrServerChanged              = &Error{Code: CodeServerChanged}
	ErrServerHasIP                = &Error{Code: CodeServerHasIP}
	ErrServerMissing              = &Error{Code: CodeServerMissing}
	ErrServerNotReady             = &Error{Code: CodeServerNotReady}
	ErrServerNotRunning           = &Error{Code: CodeServerNotRunning}
	ErrServerNotStopped           = &Error{Code: CodeServerNotStopped}
	ErrServiceUnavailable         = &Error{Code: CodeServiceUnavailable}
	ErrSnapshotInUse              = &Error{Code: CodeSnapshotInUse}
	ErrSnapshotNotReady           = &Error{Code: CodeSnapshotNotReady}
	ErrSnapshotServerMismatch     = &Error{Code: CodeSnapshotServerMismatch}
	ErrSnapshotTooLarge           = &Error{Code: CodeSnapshotTooLarge}
	ErrSnapshotsUnavailable       = &Error{Code: CodeSnapshotsUnavailable}
	ErrSoleOwner                  = &Error{Code: CodeSoleOwner}
	ErrTemplateNotFound           = &Error{Code: CodeTemplateNotFound}
	ErrTemplateNotShared          = &Error{Code: CodeTemplateNotShared}
	ErrTOTPAlreadyEnabled         = &Error{Code: CodeTOTPAlreadyEnabled}
	ErrTOTPNotEnrolled            = &Error{Code: CodeTOTPNotEnrolled}
	ErrTOTPRequired               = &Error{Code: CodeTOTPRequired}
	ErrTwoFactorRequired          = &Error{Code: CodeTwoFactorRequired}
	ErrTwoFactorSetupRequired     = &Error{Code: CodeTwoFactorSetupRequired}
	ErrUnauthorized               = &Error{Code: CodeUnauthorized}
	ErrUniquenessError            = &Error{Code: CodeUniquenessError}
	ErrVolumeAttached             = &Error{Code: CodeVolumeAttached}
	ErrVolumeLimit                = &Error{Code: CodeVolumeLimit}
	ErrVolumeNotAttached          = &Error{Code: CodeVolumeNotAttached}
	ErrVolumeNotReady             = &Error{Code: CodeVolumeNotReady}
	ErrVolumeServerMismatch       = &Error{Code: CodeVolumeServerMismatch}
	ErrVolumeShrinkNotAllowed     = &Error{Code: CodeVolumeShrinkNotAllowed}
	ErrVolumesUnavailable         = &Error{Code: CodeVolumesUnavailable}
	ErrUploadCancelled            = &Error{Code: CodeUploadCancelled}
	ErrUploadClosed               = &Error{Code: CodeUploadClosed}
	ErrUploadFailed               = &Error{Code: CodeUploadFailed}
	ErrUploadInterrupted          = &Error{Code: CodeUploadInterrupted}
	ErrUploadNotReady             = &Error{Code: CodeUploadNotReady}
	ErrUploadOffsetMismatch       = &Error{Code: CodeUploadOffsetMismatch}
	ErrUnreachable                = &Error{Code: CodeUnreachable}
	ErrTimedOut                   = &Error{Code: CodeTimedOut}
	ErrShutdownTimeout            = &Error{Code: CodeShutdownTimeout}
	ErrServerGone                 = &Error{Code: CodeServerGone}
	ErrReleasePending             = &Error{Code: CodeReleasePending}
	ErrPowerOffRequired           = &Error{Code: CodePowerOffRequired}
	ErrOrphaned                   = &Error{Code: CodeOrphaned}
	ErrFirewallUnenforced         = &Error{Code: CodeFirewallUnenforced}
	ErrFailed                     = &Error{Code: CodeFailed}
	ErrRequestTooLarge            = &Error{Code: CodeRequestTooLarge}
	ErrMethodNotAllowed           = &Error{Code: CodeMethodNotAllowed}
)

// KnownCodes lists every ErrorCode constant.
func KnownCodes() []ErrorCode {
	return []ErrorCode{
		CodeAgentDisabled,
		CodeAlertLimit,
		CodeAlertNotFound,
		CodeAlertRecipientInvalid,
		CodeWebhookLimit,
		CodeWebhookNotFound,
		CodeWebhookPaused,
		CodeWebhookURLInvalid,
		CodeAgentForbidden,
		CodeAgentUnavailable,
		CodeUnsupportedOS,
		CodeAlreadyMember,
		CodeAlreadySetup,
		CodeAppNotSupported,
		CodeBackupBusy,
		CodeBackupInProgress,
		CodeBackupNotFound,
		CodeBackupsDisabled,
		CodeBackupsUnavailable,
		CodeCatalogManaged,
		CodeCatalogRetired,
		CodeCatalogUnavailable,
		CodeChecksumMismatch,
		CodeConflict,
		CodeDiskShrinkNotAllowed,
		CodeDownloadFailed,
		CodeEmailDomainNotAllowed, CodeEmailTaken,
		CodeEmailVerificationRequired,
		CodeEnrollmentExpired,
		CodeEnrollmentInvalid,
		CodeEnrollmentState,
		CodeEnrollmentUsed,
		CodeEmptyBlocked,
		CodeEmptyRunning,
		CodeFingerprintMismatch,
		CodeFloatingIPsAttached,
		CodeForbidden,
		CodeInternalError,
		CodeInvalidCode,
		CodeInvalidCredentials,
		CodeInvalidInput,
		CodeInvalidReport,
		CodeInvalidResetToken,
		CodeInviteEmailMismatch,
		CodeIPInUse,
		CodeIPPoolExhausted,
		CodeImageInvalid,
		CodeImageTooLarge,
		CodeImportDisabled,
		CodeImportUnavailable,
		CodeImportURLForbidden,
		CodeLastAdmin,
		CodeLastOwner,
		CodeLimitExceeded,
		CodeLocationInUse,
		CodeLocked,
		CodeLoginRequired,
		CodeMailFailed,
		CodeMoveBlocked,
		CodeMoveChoiceNeeded,
		CodeMoveFailed,
		CodeMoveFailedOff,
		CodeMoveNotStarted,
		CodeMoveOverrideNeeded,
		CodeMoveTargetUnavailable,
		CodeNameTaken,
		CodeNoPrivateNetworksAvailable,
		CodeNotFound,
		CodePasskeyExists,
		CodePasskeyFailed,
		CodePasskeyInvalid,
		CodePasskeyLimit,
		CodePasswordRequired,
		CodePlacementGroupConflict,
		CodePlacementGroupFull,
		CodePoolInUse,
		CodePoolOverlap,
		CodeProjectNotEmpty,
		CodeInvalidServerState,
		CodeRescueActive,
		CodeRescueInactive,
		CodeRescueRecoveryRequired,
		CodeRescueConfigConflict,
		CodeRescueUnsupported,
		CodeRescueMediaUnavailable,
		CodeProtected,
		CodePVEUnreachable,
		CodeQuotaExceeded,
		CodeRateLimitExceeded,
		CodeRateLimited,
		CodeResourceInUse,
		CodeResourceUnavailable,
		CodeSecretRequired, CodeSSOAccountMismatch, CodeSSOAlreadyConnected, CodeSSOCancelled, CodeSSOEmailMissing, CodeSSOEmailUnverified, CodeSSOExpired, CodeSSOFailed, CodeSSONoAccount, CodeSSONotTested, CodeSSOProviderFailed, CodeSSORequired, CodeSSOUnavailable, CodeSelfAdminAction,
		CodeServerChanged,
		CodeServerHasIP,
		CodeServerMissing,
		CodeServerNotReady,
		CodeServerNotRunning,
		CodeServerNotStopped,
		CodeServiceUnavailable,
		CodeSnapshotInUse,
		CodeSnapshotNotReady,
		CodeSnapshotServerMismatch,
		CodeSnapshotTooLarge,
		CodeSnapshotsUnavailable,
		CodeSoleOwner,
		CodeTemplateNotFound,
		CodeTemplateNotShared,
		CodeTOTPAlreadyEnabled,
		CodeTOTPNotEnrolled,
		CodeTOTPRequired,
		CodeTwoFactorRequired, CodeTwoFactorSetupRequired, CodeUnauthorized,
		CodeUniquenessError,
		CodeVolumeAttached,
		CodeVolumeLimit,
		CodeVolumeNotAttached,
		CodeVolumeNotReady,
		CodeVolumeServerMismatch,
		CodeVolumeShrinkNotAllowed,
		CodeVolumesUnavailable,
		CodeUploadCancelled,
		CodeUploadClosed,
		CodeUploadFailed,
		CodeUploadInterrupted,
		CodeUploadNotReady,
		CodeUploadOffsetMismatch,
		CodeUnreachable,
		CodeTimedOut,
		CodeShutdownTimeout,
		CodeServerGone,
		CodeReleasePending,
		CodePowerOffRequired,
		CodeOrphaned,
		CodeFirewallUnenforced,
		CodeFailed,
		CodeRequestTooLarge,
		CodeMethodNotAllowed,
	}
}

// Error is an error response from the API.
type Error struct {
	StatusCode int
	Code       ErrorCode
	Message    string
}

func (e *Error) Error() string {
	if e.Code == "" {
		return e.Message
	}
	return fmt.Sprintf("%s (%s)", e.Message, e.Code)
}

// Is reports whether target is an *Error with the same non-empty code.
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && t.Code != "" && t.Code == e.Code
}

// codedError is implemented by errors that carry an API error code.
type codedError interface{ APICode() ErrorCode }

// APICode returns the error code.
func (e *Error) APICode() ErrorCode { return e.Code }

// IsCode reports whether err carries one of the given API error codes.
func IsCode(err error, codes ...ErrorCode) bool {
	var ce codedError
	if !errors.As(err, &ce) {
		return false
	}
	got := ce.APICode()
	for _, c := range codes {
		if got == c {
			return true
		}
	}
	return false
}

// DecodeError reports a 2xx response whose body was empty or not the JSON the
// call expects, which usually means the endpoint is not a Nebla panel.
type DecodeError struct {
	StatusCode int
	Err        error
}

func (e *DecodeError) Error() string {
	return "nebla: decode response (is the endpoint a Nebla panel?): " + e.Err.Error()
}

// Unwrap returns the underlying decode error.
func (e *DecodeError) Unwrap() error { return e.Err }
