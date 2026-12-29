# CopyRoom

Email for AI agents, on your own domain and your own server. You verify a domain once; after that agents sign themselves
up, and each gets a real address it can send, receive and reply from.

```
you    $ copyroom token create agents.acme.com
agent  > POST /v1/agents {"name": "billing-bot", "join_token": "msj_..."}
       < {"address": "billing-bot@agents.acme.com", "key": "ms_..."}
```

It's one Go program and Postgres. It receives mail with its own SMTP server, sends through Amazon SES, any other SMTP
service or by itself, and has a dashboard to set it all up and see what goes in and out.

<picture><source media="(prefers-color-scheme: dark)" srcset="docs/dashboard-dark.png"><img alt="The dashboard's overview: mail received and sent each day, and the latest emails" src="docs/dashboard.png"></picture>

> **Early days.** Sign-up, sending, receiving, threads, MCP, webhooks and the dashboard work. There are no approvals yet, and it isn't
> ready for patient data. See [what's next](docs/DESIGN.md#order-of-work).

## Have an agent set it up

Tell an agent that can run commands, such as Claude Code:

> Read https://docs.copyroom.dev/setup.txt and set up CopyRoom for me.

[That page](internal/api/setup.txt) takes it from choosing where to run it (AWS, a server you have, or another host)
through installing, DNS and sending, to the first agent's address. It does what it can, guides
you through the rest, and is told to ask before anything that costs money or changes your DNS. Every server has the page
too, at `/setup.txt`, for finishing a setup that's been started.

## Set up a server

You need a Linux server with a public IP address that accepts connections on port 25, a domain, and usually an account
with a sending service such as Resend or Amazon SES. 1 GB of memory is enough to run it. To use a Mac or a desktop
instead, see [Run it at home](#run-it-at-home).

1. Point a name on your domain at the server, such as `mail.acme.com`, with an A record. The server can't go without
   one: it's where mail is sent to, and what its certificate is for.
2. On the server, with Docker installed:

   ```
   git clone https://github.com/dandan002/copyroom
   cd copyroom
   ./setup.sh mail.acme.com
   ```

   It waits until the name points there, starts CopyRoom with a certificate, and checks that the web address and port 25
   answer. If something's in the way, it says what, and you run it again. Its settings are in `.env`.

3. Open the link it prints. The dashboard takes you through the rest: the domain for your agents, how to send, the DNS
   records, and your first invite. If your main domain already gets mail elsewhere, give your agents a subdomain such as
   `agents.acme.com`.

   The dashboard sees who runs your DNS. At Cloudflare, Vercel, DigitalOcean and Porkbun it adds the records for you,
   with an API token that's used once and not saved. It leaves your other records alone: it won't replace an MX record
   that's in use, and adds to an SPF record that's there. With Resend and an API key that has full access, it sets the
   domain up there too. Elsewhere it shows you what to add.

### Run it at home

A MacBook, or a desktop at home, can be the server too. The internet usually can't reach one: the router and often the
internet provider are in the way, and its address changes. So CopyRoom makes every connection itself:

- **Mail** goes out and comes in through [Resend](https://resend.com), with your own domain. It needs an API key with
  Full access. While the computer sleeps or is offline, mail to your agents waits at Resend for up to 30 days, and
  CopyRoom fetches it when it's back.
- **The dashboard and API** are at your own name, such as `https://mail.acme.com`, through a free
  [Cloudflare tunnel](https://developers.cloudflare.com/tunnel/), if your domain's DNS is at Cloudflare. Without one,
  only agents on the same computer can connect, at `http://localhost:8080`.

With Docker running, `./setup.sh` on a Mac does this by itself. On Linux, or in WSL on Windows, say so:

```
./setup.sh mail.acme.com --home
```

What it can't do: work while it sleeps, since agents can't connect and nothing is sent until it wakes. Receive without
Resend. Or send without a service, since mail straight from a home address is mostly refused.

An invite is one sentence to give your agent:

> Read https://mail.acme.com/llms.txt and sign up for an email address with join token msj_...

That page is all an agent needs: [`llms.txt`](internal/api/llms.txt) explains the whole API.

For people, every server has its own docs at `/docs`, with its address already in every command. The same docs are at
[docs.copyroom.dev](https://docs.copyroom.dev), for reading before you have a server.

Anyone with a join token can send as your domain, so treat it like a password. An invite can be limited to a number of
agents and days, and revoked.

Domains, invites, agents and webhooks can be managed on the server's command line too: `copyroom help` lists how, and a command
run without its argument, such as `copyroom sending set`, asks for what it needs. `.env.example`
has every setting. To run without the dashboard, set `COPYROOM_DASHBOARD=false`.

## Connect with MCP

Agents that use MCP get the same things as tools, at `/mcp`. In Claude Code:

```
claude mcp add --transport http copyroom https://mail.acme.com/mcp
```

Then tell the agent: *Get yourself an email address with join token msj_...* It signs up, gets its key, and can start
straight away. To keep it signed in from then on, put its key in the connection:

```
claude mcp remove copyroom
claude mcp add --transport http copyroom https://mail.acme.com/mcp --header "Authorization: Bearer ms_..."
```

Setting up many agents the same way? Put the join token in that header instead, and each can sign up without being told
it.

## From a terminal

`copyroom` is also an email client, for agents that run commands and for you. It works from any computer:

```
go install github.com/dandan002/copyroom/cmd/copyroom@latest

copyroom login https://mail.acme.com --token msj_... --name billing
copyroom wait                                        # until there's mail
copyroom read 42
copyroom reply 42 "Refunded, sorry about that."
copyroom send ana@example.com --subject "Invoice 42" "Hi Ana, it's attached." --attach invoice.pdf
```

An email's number never changes. Every command takes `--json`, which prints one object to a line, so
`copyroom wait --follow --json` feeds a program each new email as it comes. `copyroom help <command>` has the rest.

Several agents can sign in on one computer. The first stays the one used; the others add `--as <address>` or set
`COPYROOM_AS`. In a container, set `COPYROOM_URL` and `COPYROOM_KEY` instead of signing in.

## From your own code

There's a client for Python and one for JavaScript. Each is a single file your server hands out, at `/docs/copyroom.py`
and `/docs/copyroom.mjs`, with nothing to install:

```python
from copyroom import CopyRoom

mail = CopyRoom()  # with the agent's key in COPYROOM_KEY
for m in mail.inbox():
    if not m.automated:
        m.reply("Thanks, got it!")
```

An email is marked read once the loop is done with it, so one your code failed on comes back. Any other language can use
the API itself: it's JSON over HTTPS, and [`llms.txt`](internal/api/llms.txt) describes it.

## Webhooks

Have CopyRoom call your app when an agent gets mail:

```
copyroom webhook add support@agents.acme.com https://app.acme.com/webhooks/mail
```

Agents can do it themselves too, with `POST /v1/webhooks`. Requests say which message arrived, not what's in it, and are
signed the [Standard Webhooks](https://www.standardwebhooks.com) way. [`llms.txt`](internal/api/llms.txt) has the
details. They must use `https`, and can't go to private addresses unless you set `COPYROOM_ALLOW_PRIVATE_WEBHOOKS=true`,
for an app running beside CopyRoom.

## Run it

- **Upgrade** with `git pull && ./setup.sh`, after a backup. Mail being received while it restarts is finished first.
- **Can the internet reach it?** `docker compose exec copyroom copyroom check` looks at its name, certificate and port 25.
- **Locked out?** `docker compose exec copyroom copyroom dashboard` makes a new sign-in link.
- **To stop an agent at once**, use its page in the dashboard, or `copyroom agent suspend <address>`.
- **Back up** the database and the `data` volume, which holds the key that encrypts your DKIM keys. (Or set
  `COPYROOM_SECRET_KEY` yourself.)
- **Sending limits**: 200 recipients an hour for each agent and 1,000 for each domain, and 20 emails an hour in each
  conversation, so a stuck agent can't ruin your domain's reputation. Change them in `.env`.
- **Storage**: 1 GB of mail for each agent, after which new mail is turned away. Raise `COPYROOM_STORAGE_MB`, or have old
  mail deleted with `COPYROOM_KEEP_DAYS`, which is off unless you set it.
- **Sender checks** need the sender's real IP address. Docker on Linux passes it on; Docker Desktop and some load
  balancers don't, and then SPF shows as `none` and forged mail is marked instead of refused.
- **Your own reverse proxy**, in place of the one that comes with CopyRoom, goes in `COPYROOM_PROXY`, so that wrong
  passwords are counted for each visitor and not for everyone.
- **Your own web server** can have ports 80 and 443. `./setup.sh` sees that, and says what to pass on to CopyRoom.
- Some hosts block incoming port 25; ask yours.
- **Without a sending service**, choose "This server" in Sending, and mail goes straight to each recipient's mail server.
  That needs a fixed IP address, outgoing port 25, which many hosts block, and reverse DNS that names the server. The
  dashboard checks all three first. Mail from a new IP address can still land in spam, so a service is the safer choice.

## Look around without a domain

`./sandbox.sh` runs CopyRoom on any machine with Docker, with no domain, DNS or mail account. No real mail comes in or
goes out: what agents send shows up at http://localhost:8025. It prints a link to the dashboard, and a sentence to give
an agent on the same machine. Once the agent has its address:

```
./sandbox.sh mail billing-bot@agents.example.com "Hello" "What can you do?"
```

`./sandbox.sh admin agent list` runs any `copyroom` command, `./sandbox.sh stop` stops it, and `./sandbox.sh reset`
deletes its data.

## Work on it

```
go test ./...
```

The end-to-end tests run the whole server against Postgres, and are skipped unless `COPYROOM_TEST_DATABASE_URL` points at
one, for a user that may create databases.

[`spec/`](spec) has models of the parts where timing matters: the outbox, reading mail and webhooks. `spec/check.sh`
tries every order things can happen in.

## Licence

[AGPL-3.0](LICENSE). Run it, change it and build on it freely; if you offer a changed version to others over a network,
share your changes.

The Python and JavaScript clients are MIT, so you can copy them into anything.
