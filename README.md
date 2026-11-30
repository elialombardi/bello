# Bello

Bello is a collaborative board workspace with JWT sessions, board invitations, real-time chat, and asynchronous email and Telegram notifications.

## Run locally

With Docker running, copy `.env.example` to `.env`, replace the example passwords and JWT secret, and run:

```text
docker compose -p bello-trello up --build --wait
```

Open <http://localhost:8080>. The backend exposes `/api/healthz` for liveness and `/api/readyz` for PostgreSQL and Redis readiness through the frontend proxy. Only the frontend port is published, on loopback by default. If you change the browser-facing URL, update `PUBLIC_ORIGIN` to match. Use distinct secrets and TLS for a non-local deployment.

Use the sun or moon icon in the workspace toolbar to switch between light and dark themes. The choice is kept for the current browser tab session, including page reloads.

Use `docker compose -p bello-trello ps` to check that all four services are healthy. If startup fails, `docker compose -p bello-trello logs backend postgres redis frontend` shows which service failed.

To stop the services without deleting data:

```text
docker compose -p bello-trello down
```

The `postgres-data`, `redis-data`, and `comment-images` volumes survive `down` and are reused on the next `up` with the same project name. Do not pass `--volumes` unless you intend to delete that project's data.

On a board, drag a card directly or grab a list by its title. With the card or list title focused, press Space to start, an arrow key to move, Space to drop, or Escape to cancel. Click a card or press Enter to edit it. You can also move a card to another list from its edit dialog. **My cards** shows cards assigned to you; turn it off to reorder cards.

Open **Chat** from a board's toolbar to message its members. The chat panel reconnects automatically and reloads the latest messages after a disconnect.

Open a card to read or post comments in the **Edit card** dialog. Comments appear to the right of the card fields on wide screens and below them on smaller screens. The card's **Comments** icon opens the same dialog and focuses the comment field. Type `@` to suggest board members. Paste a screenshot into the comment field or use **Upload images** to attach up to three PNG, JPEG, or GIF files (4 MiB each).

Comments support Markdown, including headings, lists, links, inline code, and fenced code blocks. Select code in the comment box (or place the cursor where you want a new block), pick a **Code language**, and select **Insert code block**. The picker includes Plain text, Bash / Shell, C, C++, C#, CSS, Diff, Go, HTML / XML, Java, JavaScript, JSON, Kotlin, Markdown, PHP, Python, Ruby, Rust, SQL, TypeScript, and YAML. Use the image attachment controls to share images; raw HTML and Markdown image embeds are not rendered.

Select **Edit comment** on a comment you authored to change its text. Other users, including administrators, cannot edit it. Existing attachments stay in place, and the comment is marked **Edited**.

### Account roles

Existing and newly registered accounts start as **User**. **Administrators** can look up an account by username and promote or demote it in **Settings → User roles**. They cannot change their own role. Account roles don't grant access to other boards or replace board ownership and membership.

Start the updated backend and register the account you want to promote. Then run the following from the Compose project directory, replacing `alice` with that account's username:

```text
docker compose -p bello-trello exec backend /app/server promote-admin alice
```

For a host-run backend, run `go run ./cmd/server promote-admin alice` from `backend` with the same PostgreSQL configuration as the server. Refresh the browser to see the new role. The API checks the current database role even for sessions issued before the change.

### Import a Trello board

In Trello, open the board menu and use **Print, export, and share → Export as JSON**. In Bello, open **Your boards → Import Trello**, choose the JSON, and review the preview. Enter an existing Bello username for each Trello member you want to map, then select **Import board**. This creates a separate board owned by you and does not change existing boards. Mapped accounts gain board access. Bello uses the first mapped assignee per card; cards without a match are assigned to you.

The import preserves list and card order, descriptions, due dates, and comments present in the file. Trello's board export includes only the 1,000 most recent actions, which include comments. Imported comments retain their original dates and credit their Trello authors separately from the importing account. Archived items are prefixed with `[Archived]` and remain visible. Card attachment links appear in **Edit card**; files are not copied, and private links may still require Trello access. Labels, checklists, and board export back to Trello are not included.

The JSON request must be at most 12 MiB. Imports support up to 500 lists, 2,000 cards, 500 members, and 10,000 actions. Titles (including any archive prefix), descriptions, and comments must fit Bello's existing limits. Malformed imports do not create a partial board.

### Comment image storage

Set `S3_BUCKET` and `AWS_REGION` to use a private S3 bucket. Give the backend `s3:PutObject`, `s3:GetObject`, and `s3:DeleteObject` access to the bucket's `card-comments/` prefix. The backend uses the standard AWS credential chain; for local Compose, the AWS credential environment variables in `.env.example` are passed through. For an S3-compatible service, set `S3_ENDPOINT` to its URL as seen from the backend. The browser never receives S3 credentials or a public object URL.

With `S3_BUCKET` unset, images use the `comment-images` Compose volume. A host-run backend defaults to `data/comment-images` relative to its working directory; override it with `COMMENT_IMAGES_DIR`. This is a startup choice, not failover on S3 errors. Keep the chosen store and its files when redeploying, and copy existing objects under the same keys before switching storage. Use a shared S3 bucket for multiple backend hosts.

For host-run development, run `npm run dev` in `frontend`. Set the backend's `PUBLIC_ORIGIN` to the exact Vite URL (normally `http://localhost:5173`). Vite proxies to port `3000` unless its `BACKEND_URL` is set. The Go server accepts `HTTP_HOST` and `HTTP_PORT` overrides for a host-run backend.

### Debug in VS Code

Open `bello.code-workspace` with Docker running. Install Go and Node.js on your `PATH`, install the recommended **Go** extension, and use **Go: Install/Update Tools** to install `dlv`. Copy `.env.example` to `.env` if needed, replace the sample secrets, and run `npm ci` in `frontend` if dependencies are not installed. For debugging without email or Telegram notifications, leave `SMTP_HOST` and `TELEGRAM_BOT_TOKEN` empty in `.env`; for a host-run Mailpit or MailHog, use `SMTP_HOST=localhost`.

In **Run and Debug**, choose **Debug full stack** and press F5. VS Code starts PostgreSQL and Redis in the separate `bello-trello-debug` Compose project, launches the Go server with Delve, and opens Chrome at <http://127.0.0.1:5173> once the backend and Vite are ready. Set breakpoints in `backend` and `frontend/src`. **Debug Go backend** and **Debug React in Chrome** also work separately; the Chrome configuration expects the local backend to be running.

After debugging, use **Tasks: Terminate Task** to stop Vite if it is still running, and **Tasks: Run Task → Stop debug databases** to stop PostgreSQL and Redis without deleting their debug volumes.

## Run the single application image

The root Dockerfile bundles the frontend and API on port `8080`. PostgreSQL and Redis still run separately. As an alternative to the full Compose stack, build and run the image from the repository root with your configured `.env`:

```sh
docker build -t bello .
docker compose -p bello-trello up -d --wait postgres redis
docker run --rm --name bello --network bello-trello_default \
  -p 127.0.0.1:8080:8080 --env-file .env -e POSTGRES_HOST=postgres \
  --add-host host.docker.internal:host-gateway \
  -v bello-trello_comment-images:/app/comment-images bello
```

Open <http://localhost:8080>. Keep `PUBLIC_ORIGIN` aligned with the browser URL. Stop the full Compose stack first if it's already using port `8080`.

## REST API

Write requests must send the matching `Origin` (by default `http://localhost:8080`). Requests with a body use `Content-Type: application/json`. Registration and login set an HttpOnly session cookie; clients should retain it and send it on subsequent requests. Sessions expire after two hours. Logout clears the browser cookie.

| Path | Methods and behavior |
| --- | --- |
| `/api/auth/register`, `/api/auth/login` | `POST` with `email` and `password`; registration also takes `username`. |
| `/api/auth/me`, `/api/auth/logout` | `GET` current user, including `role`; `POST` to log out, respectively. |
| `/api/import/trello/preview`, `/api/import/trello` | `POST` with the Trello JSON object in `board`; the import also accepts `member_map`, an object mapping Trello member IDs to Bello usernames. Preview does not create a board. |
| `/api/admin/users/:username` | Administrator-only `GET` account ID, username, and role; `PATCH` with `{"role":"user"}` or `{"role":"administrator"}` to change another account's role. |
| `/api/boards` | `GET` accessible boards, `POST` with `title`. |
| `/api/boards/:boardId` | `GET` the board with members, ordered lists and cards; owner-only `PATCH` with `title` and `DELETE`. |
| `/api/boards/:boardId/members` | `GET` member IDs and usernames; owner-only `POST` with a registered `username` to grant membership. |
| `/api/boards/:boardId/invite-candidates?q=…` | Owner-only `GET`: up to 10 username prefix matches, excluding existing board members. |
| `/api/boards/:boardId/lists[/:listId]` | `GET` collection or list; `POST` to the collection with `title`; `PATCH` a list with `title` and/or zero-based `position`; `DELETE` a list and its cards. |
| `/api/boards/:boardId/lists/:listId/cards[/:cardId]` | `GET` collection or card; `POST` to the collection with `title` and required `assignee_id`; `PATCH` or `DELETE` a card. |
| `/api/boards/:boardId/chat/messages` | `GET` the latest 50 messages in chronological order; members only. |
| `/api/boards/:boardId/cards/:cardId/comments` | `GET` newest comments (optional `before` comment ID); `POST` multipart `body` and/or repeated `images` fields. Members only. |
| `/api/boards/:boardId/cards/:cardId/comments/:commentId` | Author-only `PATCH` with a JSON `body`. Returns the updated comment; attachments are unchanged. |
| `/api/boards/:boardId/cards/:cardId/comments/:commentId/images/:imageId` | `GET` an image through the authenticated API. Members only. |
| `/api/notifications[?before=:notificationId]` | `GET` your inbox, newest first, with the total unseen count and a cursor when more entries are available. |
| `/api/notifications/:notificationId` | `PATCH` with `{"seen": true}` or `{"seen": false}`. |
| `/api/settings/notifications` | `GET` your channel settings; `PATCH` any of `email_enabled`, `email_chat_alerts`, or `telegram_chat_alerts`. |
| `/api/settings/telegram/link` | `POST` to generate a short-lived link; `DELETE` to unlink and invalidate pending links. |
| `/api/settings/telegram/test` | `POST` to queue a test message for your linked chat (`202`, at most once every 30 seconds). |

IDs are UUIDs. Card bodies also accept `description` and RFC 3339 `due_date`; `due_date: null` clears the date. A card's assignee must belong to its board and cannot be cleared. To move a card, send `list_id` in a `PATCH` to its **current** list's card URL. Include a zero-based `position` to insert it there, or omit `position` to append to the destination. A `position` without a new list reorders within the current list. New lists and cards append to their parent.

To run backend integration tests, set `TEST_POSTGRES_URL` and `TEST_REDIS_URL` to local test instances, then run `go test ./...` from `backend`. The PostgreSQL user needs permission to create and drop a temporary schema.

### Chat protocol

Upgrade `/ws/chat/:boardId` using the same session cookie and configured browser origin. The server sends `{"type":"ready"}` when the board subscription is active. Send a text frame containing `{"message":"Hello"}` with an optional `requestId` string. A successful write is persisted before broadcast; events carry `id`, `sequence`, `userId`, `username`, `boardId`, `message`, and `timestamp`. With a `requestId`, the sender also receives a `sent` frame containing that ID and the persisted event, or an `error` frame. Use the message ID to deduplicate history, acknowledgements, and live events. Redis Pub/Sub does not replay events; recent history is recovered from PostgreSQL.

## Notification configuration

Use the navbar bell to view notifications and mark them seen or unseen. Board membership is your board subscription, and the current card assignee is automatically subscribed to that card. The inbox alerts you when someone adds you to a board, assigns you a card, or mentions your username in a card comment. Editing a comment only alerts newly added mentions. The inbox works without email or Telegram.

Open **Settings → Notifications** to manage your channels. Email and both channels' chat alerts start turned off. Assigning or reassigning a card notifies the assignee through enabled channels. Chat alerts exclude the sender and do not include the message body. Due-date reminders and Done alerts are not included.

- **Email:** Run MailHog or Mailpit with SMTP on port `1025`. For a host-run SMTP catcher reached from Docker, use `SMTP_HOST=host.docker.internal`, `SMTP_PORT=1025`, and leave `SMTP_USER` and `SMTP_PASSWORD` blank. The catcher must accept connections from Docker; restrict it to your local machine and Docker network. When running the backend on the host, use `SMTP_HOST=localhost`. For a real mail server, set `SMTP_HOST`, `SMTP_PORT`, `SMTP_USER`, `SMTP_PASSWORD`, and `SMTP_FROM` to the provider's values.
- **Telegram:** Create a dedicated bot with [@BotFather](https://t.me/BotFather), put its token in `TELEGRAM_BOT_TOKEN` in `.env`, and restart the backend. The bot uses long polling; do not configure a webhook for it. In Settings, select **Link Telegram**, then **Open Telegram** and press **Start** in the private chat within ten minutes. Keep the one-time link private. Sending `/start` directly to the bot displays your chat ID, but only the Settings link authorizes delivery. Use **Test Notification** after the page shows the chat is linked. Leave the token blank to disable Telegram delivery.

Leave `SMTP_HOST` empty to disable email delivery. Production SMTP requires TLS; unencrypted, unauthenticated SMTP on port `1025` is for a local catcher only.

PostgreSQL stores delivery jobs, and a worker claims them through a Redis List. Delivery is asynchronous. Transient failures are retried with backoff, including Telegram's rate-limit delay. Delivery is at least once: a provider may accept a message just before a worker loses its claim, in which case a retry can send a duplicate.
