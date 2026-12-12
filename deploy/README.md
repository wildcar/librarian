# Deployment on the Ubuntu server

Copies of the files installed on `homesrv`; keep them in sync when changing the server.

| File | Installed at |
|------|--------------|
| `librarian.service` | `/etc/systemd/system/librarian.service` |
| `apache-lib.iishu.ru.conf` | `/etc/apache2/sites-available/lib.iishu.ru.conf` (`a2ensite lib.iishu.ru`) |
| `certbot-reload-apache.sh` | `/etc/letsencrypt/renewal-hooks/deploy/reload-apache.sh` |

Secrets live in `/etc/librarian/librarian.env` (root:librarian 640), never here.

Update the running service:

```
go build -o bin/librarian ./cmd/librarian
sudo install -m 755 bin/librarian /usr/local/bin/librarian
sudo systemctl restart librarian
curl -s https://lib.iishu.ru/health
```

Certificate: `certbot certonly --webroot -w /var/www/html -d lib.iishu.ru` (the port-80 vhost keeps `/.well-known/acme-challenge/` open).

Connecting an assistant: add an MCP connector with URL `https://lib.iishu.ru/mcp`; it opens the authorization
page, the owner allows it by the letter (ADR-0007) and can disconnect it on `/assistants`. Clients without OAuth
use the account token instead: header `Authorization: Bearer <token>` (`librarian token create --account <id>`;
one token per account, a new one replaces the old).

Web interface (ADR-0007): the same address, every path but `/mcp` and `/health`. The env file sets
`LIBRARIAN_PUBLIC_URL=https://lib.iishu.ru`, `SMTP_ADDR=127.0.0.1:25` (local Postfix, no login) and
`MAIL_FROM=library@iishu.ru`. An e-mail logs in only after `librarian account email <id> <e-mail>`;
`librarian login-link <e-mail>` prints a one-time link when a letter does not arrive.

Entry without a letter (SPEC 1a): an application that holds an account's key asks `POST http://127.0.0.1:8090/login/ticket`
(`Authorization: Bearer <key>`, body `{"next": "/doc/<id>"}`) and sends the person to the `url` of the answer; the address
is built from `LIBRARIAN_PUBLIC_URL`. «ИИшечка» does this for its users. Entries are in `journalctl -u librarian`
(`login: account <id> entered by a ticket …`). `librarian token create` ends the sessions the old key opened.

Background processing: `serve` runs the pipeline for new files after uploads and hourly when `ROUTER_URL`/`ROUTER_TOKEN`
are set; `LIBRARIAN_AUTO_LIMIT_USD` (default 1) is the OCR estimate it may spend without the owner's «Обработать».
Uploaded files live in `/var/lib/librarian/accounts/<id>/files/`.

Search by meaning: `LIBRARIAN_EMBED_URL=http://127.0.0.1:8091` in the env file points at the local embedding
service (unit `agentish-embed`, installed by the deploy of «ИИшечка»; `journalctl -u agentish-embed`). Without the line, or while the service is down, search
goes by words; missing vectors are made on the next worker pass (hourly, or after an upload).
