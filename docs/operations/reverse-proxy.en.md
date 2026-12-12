---
title: Reverse proxy and sub-paths
---

# Reverse proxy and sub-paths

These Nginx examples assume the proxy shares the application's host, the application listens on `127.0.0.1:8000`, and the certificate files already exist. A containerized proxy must use the application service name on a shared network, not the proxy container's own loopback address.

Under **System Settings → Network Configuration → Trusted reverse proxies**, enter the proxy IP or CIDR seen by the application. Only trusted proxies can forward the client address and protocol for login throttling and secure cookies. The application reads the address chain from right to left, skipping trusted proxies.

## Root deployment {#root}

For `https://releases.example.com`, preserve the original request path:

```nginx
server {
    listen 443 ssl;
    server_name releases.example.com;
    ssl_certificate /etc/letsencrypt/live/releases.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/releases.example.com/privkey.pem;

    location / {
        proxy_pass http://127.0.0.1:8000;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }
}
```

Set **System Settings → Basic Environment → Public Base URL** to `https://releases.example.com`.

## Sub-path deployment {#subpath}

For `https://example.com/releasetracker`, backend routes remain `/api`, `/assets`, and so on. Strip the `/releasetracker/` prefix exactly once at the proxy:

```nginx
server {
    listen 443 ssl;
    server_name example.com;
    ssl_certificate /etc/letsencrypt/live/example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/example.com/privkey.pem;

    location = /releasetracker {
        return 308 /releasetracker/;
    }
    location /releasetracker/ {
        proxy_pass http://127.0.0.1:8000/;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }
}
```

Keep the trailing `/` on `proxy_pass` so Nginx replaces the matched prefix with `/`. Sign in locally first, set **Public Base URL** to `https://example.com/releasetracker`, then reopen the site at its external URL.

| Browser request | Request forwarded to the backend |
| --- | --- |
| `/releasetracker/` | `/` |
| `/releasetracker/assets/...` | `/assets/...` |
| `/releasetracker/api/...` | `/api/...` |
| `/releasetracker/auth/oidc/provider/callback` | `/auth/oidc/provider/callback` |

The public base URL sets the frontend base path and OIDC callback URL. Backend routes stay unchanged, so the proxy must strip the prefix.

## Verify {#verify}

Run `nginx -t`. If it passes, reload the proxy and verify the following.

1. Both the homepage and direct navigation to `/trackers` work, including the prefix for sub-path deployments.
2. Open `/api/health/ready` at the external address (`/releasetracker/api/health/ready` in the sub-path example). Confirm it returns JSON and check the browser network panel for asset 404s.
3. Notification links use the external address. With OIDC, the registered callback exactly matches [OIDC configuration](accounts-and-oidc.md#oidc).
4. For [repository webhooks](../guides/trackers.md#repository-webhooks), verify the Git platform can reach the full receiver URL, including any subpath.

Leave the public base URL blank for local access. For external access, enter the full HTTPS URL including any sub-path. Forwarded headers cannot correct a wrong URL. See [Proxy troubleshooting](../reference/troubleshooting.md#proxy).
