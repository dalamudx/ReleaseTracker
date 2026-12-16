---
title: Administrator and OIDC
---

# Administrator and OIDC

ReleaseTracker has one stable administrator identity, with no registration, multi-tenancy, or RBAC. Renaming the administrator does not transfer privileges. OIDC adds a login method for that same administrator; it never creates users.

For first login, see [Installation and first run](../getting-started/installation.md).

## Account information {#profile}

Open the user menu in the sidebar and select **User Settings → Account**. The username is read-only. Changing or clearing your email does not affect sign-in or OIDC binding.

Select **Change avatar** and choose a PNG, JPEG or WebP image up to 2 MB. Drag the image or use the arrow keys to reposition it, and adjust the zoom slider to preview the crop. Select **Save changes** to apply it. To return to your username initial, select **Remove avatar** and save.

Only the cropped 128 × 128 image leaves your browser. The server validates and re-encodes it as PNG. The avatar is stored in the instance database and included in instance backups and restores. No additional volume is needed.

## Local password recovery {#password-recovery}

If you forgot the password or the old default is disabled, run this on the host:

```bash
docker exec -it releasetracker releasetracker reset-admin-password
```

The first `releasetracker` is the container name, the second is the executable. Enter the new password twice at the prompts (at least 8 characters, up to 72 bytes), not on the command line. Resetting it revokes all sessions. If setup is still pending, this command completes it and invalidates the setup code. If the administrator record is missing, restore a trusted backup.

## Bind OIDC {#oidc}

1. Configure [HTTPS and BASE URL](reverse-proxy.md).
2. Register an application at the IdP with callback `{BASE URL}/auth/oidc/{slug}/callback`, using the same `slug` as below.
3. Create a provider under **System Settings → OIDC**; prefer Discovery.
4. Sign in locally, enter the current local password in the administrator binding action, and complete authorization at the IdP.
5. Confirm the binding, then test signing out and back in through OIDC. Keep the local password for recovery.

| Field | Requirement |
| --- | --- |
| Slug | Lowercase letters, digits, and hyphens; immutable after creation |
| Client ID / Secret | Supplied by the IdP; a blank Secret on edit keeps the stored value |
| Issuer URL | HTTPS Discovery address matching the token issuer |
| Manual endpoints | Configure without Discovery; authorization, Token, JWKS, and related endpoints require HTTPS |
| Scopes | Default `openid email profile`; must include `openid` |

Provider configuration alone does not enable login. One provider and one validated issuer + subject binding are supported, with no automatic email-based account matching. Unbind with local password confirmation before changing or deleting a bound provider.

## Sign-in troubleshooting {#api}

Never share tokens, client secrets or authorization callback URLs.

For login failures, follow [OIDC troubleshooting](../reference/troubleshooting.md#oidc), rather than disabling signature validation or weakening identity binding.
