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

Public Base URL sets the frontend base path and OIDC callback URL.

## Verify {#verify}

Run `nginx -t`, reload Nginx, and check:

1. The homepage and direct `/trackers` loads work (with any sub-path prefix).
2. External requests to `/api/health/ready` return JSON with no 404s on static assets.
3. Notification links use the external URL, and OIDC callbacks or [repository webhook](../guides/trackers.md#repository-webhooks) endpoints match Public Base URL and are reachable.

Leave Public Base URL blank for local-only access; external deployments require the full HTTPS URL (including sub-path), as forwarded headers cannot fix a wrong URL. See [Proxy troubleshooting](../reference/troubleshooting.md#proxy).
