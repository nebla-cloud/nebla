# Single sign-on

Let people log in to Nebla with an identity provider you already run. Any provider that supports OpenID Connect works,
such as Authentik, Keycloak, Authelia or Pocket ID. A panel has one provider.

## Set it up

1. In Nebla, open **Admin → Settings → Sign-in** and copy the callback address. It is your `PANEL_BASE_URL` followed by
   `/v1/auth/sso/callback`, so set `PANEL_BASE_URL` to the address people really use.
2. In your provider, create a confidential OpenID Connect client (also called an application) with that callback address,
   the authorization code flow and the scopes `openid`, `profile` and `email`. ID tokens must be signed with a key pair,
   such as RS256. In Authentik, that means choosing a signing key.
3. Back in Nebla, fill in the button name, the provider address, the client ID and the client secret, then save. Nebla
   contacts the provider first and refuses to save if it doesn't answer correctly.
4. Log out and use the new button to check it.

The provider address is the issuer URL. It must start with `https://`, except on `localhost`, and the panel has to trust
its certificate. Nebla stores the client secret encrypted with `PANEL_SECRET_KEY` and never shows it again.

## Who gets in

- **Connected accounts** are logged in. Nebla recognises people by their user ID at the provider, not by their email.
- **People without an account** get one on their first login. They are never admins. Turn off "Create accounts for new
  people" to allow only existing accounts and people with an invitation. Allowed email domains always apply.
- **People who already have an account** with the same email confirm it once with their Nebla password or a passkey. You can
  also connect your own account under **Account settings → Single sign-on**.

The provider has to mark email addresses as verified. If yours doesn't, and people can't change their address there
themselves, turn on "Trust this provider's email addresses".

A login lasts 24 hours, so removing someone at the provider ends their panel access within a day. To end it at once, delete
their account in **Admin → Users**. API tokens they made belong to the project and keep working until you revoke them.

Accounts made this way have no password. Someone can add one with "Forgot password?" if email is set up, or an admin can set
one.

## Only allow single sign-on

Once someone has logged in with the current settings, you can turn on "Only allow single sign-on":

- Members can no longer log in with a password or passkey, sign up or reset a password. Members who logged in another way are
  signed out.
- Admins can still use a password or passkey through "Admin sign-in" on the login page, so a broken provider can't lock you
  out. Keep a password on at least one admin account.

Changing the provider address or the client ID turns this off again.

## Two-factor

A single sign-on login meets the panel's two-factor rule. Nebla can't check that your provider asks for a second factor, so
turn it on there.

## If it doesn't work

People see a short message on the login page. The panel log has the reason, in lines that start with `sso:`.

- **No provider answered correctly:** open `<provider address>/.well-known/openid-configuration` from the panel's machine.
  The `issuer` in it must match the address you entered.
- **The sign-in took too long:** the browser came back on a different address from the one it started on. Check
  `PANEL_BASE_URL`.
- **Moving to another provider:** everyone has to connect their account again, and accounts without a password need one from
  an admin first.
- **Someone's account at the provider was recreated:** choose **Disconnect single sign-on** for them in **Admin → Users**, so
  they can connect the new one.
