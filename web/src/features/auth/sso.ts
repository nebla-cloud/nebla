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

const messages: Record<string, string> = {
  sso_cancelled: 'The sign-in was cancelled.',
  sso_expired: 'That sign-in took too long, or cookies are blocked. Try again.',
  sso_unavailable: "Single sign-on isn't available right now. Try again in a few minutes.",
  sso_no_account:
    "You don't have a Nebla account yet. Ask your administrator to create one or to invite you.",
  sso_email_missing:
    "Your provider didn't send an email address, so Nebla can't create an account.",
  sso_email_unverified:
    "Your provider doesn't say your email address is verified. Verify it there, or ask your administrator.",
  sso_account_mismatch:
    'Your Nebla account is connected to a different sign-in. Ask your administrator to disconnect it.',
  sso_already_connected: 'That sign-in is already connected to another Nebla account.',
  email_domain_not_allowed: 'New accounts are limited to certain email domains.',
  email_verification_required: 'Verify your email before logging in.',
}

/** The message for the sso_error the panel adds when single sign-on fails, or null without one. */
export function ssoErrorText(code: unknown): string | null {
  if (typeof code !== 'string' || !code) return null
  return Object.hasOwn(messages, code)
    ? messages[code]!
    : "The sign-in didn't work. Try again, or ask your administrator."
}

/** Starts single sign-on. The panel redirects on from here, so this is a full page load. */
export function ssoStart(next?: string | null): string {
  return '/v1/auth/sso/start' + (next ? `?next=${encodeURIComponent(next)}` : '')
}

export const ssoConnectStart = '/v1/auth/sso/start?connect=1'
