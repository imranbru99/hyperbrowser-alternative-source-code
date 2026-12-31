<p align="center"><img src="web/static/icon.svg" width="72" alt="Cabstand logo"></p>
<h1 align="center">Cabstand: Hyperbrowser alternative in Go</h1>
<p align="center">Self-hosted browser infrastructure for scripts and AI agents: headless Chrome on your own machines, driven with Puppeteer or Playwright.<br>Full source code: public site, user panel, team roles, billing, support desk and admin.</p>

![The overview: browsers that are on the road, a program that needs a sign-in, minutes and costs](docs/screenshots/today.jpg)

## What it does

Hyperbrowser is a hosted service that gives AI agents and scripts browsers in the cloud, over an API and the DevTools protocol. Cabstand does this on machines you own. It also answers what a team asks later: who started this browser, what was it for, what did it do, and what did it cost?

- **One call, one browser**: a fresh, empty Chrome for each session, with a purpose, a time limit, allowed sites, window size, language and time zone
- **Your programs stay as they are**: connect Puppeteer or Playwright to one address
- **Machines connect outward**: one Go program finds the installed Chrome or Chromium. No port is opened
- **A person takes over**: a program asks for a sign-in or a decision, you use the live page and give it back. What you type is not written down
- **A record you can replay**: pictures, commands, requests, console and errors on one time line. Pictures and files are stored encrypted
- **Pages with one call**: clean text, Markdown, HTML, links, picture, PDF, or fields by CSS selectors
- **Crawls with a plan**: you see what would be read before it starts, with limits and a pause between pages
- **Watches**: what is different on this page since last week, line by line, and an alarm for it
- **Profiles**: a sign-in with an owner, a purpose, its sites and an end, lent to one session at a time
- **Limits and costs**: a queue, limits for each key and machine, browser minutes by purpose, key and machine

## What it will not do

Hosted browser services are often listed with captcha solving, disguised browsers and changing addresses. Cabstand has none of this, on purpose:

- **It says who it is.** Every request carries `Cabstand/1.0` and a link to a page that explains the visit. Automation is not hidden, and a program cannot take the name away
- **No captchas are solved**, no blocks are avoided with other addresses, and no sign-in or payment is passed by. A page that asks for a person is handed to a person
- **robots.txt is followed** for single pages, crawls and watches, with the pause a site asks for. A site that answers with 429 or 503 gets a rest, and after the third time the crawl stops

If you need the opposite, this is the wrong tool.

## Screenshots

| A person has taken over | A record |
| --- | --- |
| ![The live page of a session with a sign-in form and the question of the program](docs/screenshots/live.jpg) | ![Pictures and the time line of a session that has ended](docs/screenshots/session.jpg) |

| One page, read | What is different since last week |
| --- | --- |
| ![Fields, picture and Markdown of a page](docs/screenshots/page.jpg) | ![Two states of a price list compared line by line](docs/screenshots/watch.jpg) |

| A crawl | Costs |
| --- | --- |
| ![Pages of a crawl with their results](docs/screenshots/crawl.jpg) | ![Browser minutes by purpose, key and machine](docs/screenshots/numbers.jpg) |

| Machines | Administration |
| --- | --- |
| ![Two machines and the browsers on them](docs/screenshots/machines.jpg) | ![Sites closed for everybody and all machines](docs/screenshots/admin.jpg) |

| Public site | On a phone |
| --- | --- |
| ![Home page](docs/screenshots/home.jpg) | <img src="docs/screenshots/mobile.jpg" width="220" alt="The overview on a phone"> |

The people, keys and older sessions of the demo are invented. The recorded sessions were made with real browsers in the lamp shop for practice that comes with the app.

## Use it from a program

Start the demo as described under [Quick start](#quick-start) and create a key under **API keys**.

```js
import puppeteer from 'puppeteer-core';

const answer = await fetch('http://127.0.0.1:8080/api/v1/sessions', {
  method: 'POST',
  headers: { Authorization: `Bearer ${process.env.API_KEY}`, 'Content-Type': 'application/json' },
  body: JSON.stringify({ purpose: 'Check the shop', minutes: 5, wait: 30 }),
});
const { ticket_url } = await answer.json();

const browser = await puppeteer.connect({ browserWSEndpoint: ticket_url, defaultViewport: null });
const page = await browser.newPage();
await page.goto('http://127.0.0.1:8080/practice/lamps');
console.log(await page.$$eval('.lamp h2', all => all.map(x => x.textContent)));
await browser.close();
```

With Playwright it is `chromium.connectOverCDP(ticket_url)`. To read a single page you need no session:

```bash
curl -X POST "http://127.0.0.1:8080/api/v1/pages" \
  -H "Authorization: Bearer $API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"url": "http://127.0.0.1:8080/practice/lamps/2", "want": ["markdown"], "fields": {"name": "h1", "price": ".price"}}'
```

Sessions, records, files, questions to a person, pages, crawls and watches are described under **Docs** in the running app.

## Connect a machine

A machine needs Linux or macOS with Chrome or Chromium, and this program. It calls the server; the server never calls it.

1. In the panel, open **Machines**, then **Connect a machine**. You get a token once
2. On the machine:

```bash
go build -o cabstand .
export CABSTAND_TOKEN=st_...
./cabstand stand -server https://browsers.example.com -browsers 4
```

| Option | Meaning |
| --- | --- |
| `-browsers` | How many may run at once (3) |
| `-memory` | Megabytes for one browser before it is closed (2000, Linux) |
| `-allow-private` | Private addresses that browsers may open, such as `shop.internal:8080` |
| `-chrome`, `-dir`, `-ports` | Path of Chrome, folder for running sessions, local ports for the gates |
| `-no-sandbox` | Without the sandbox of Chrome. Only inside of a container that has no other way |

If the line breaks, running sessions go on for up to 40 seconds and continue when it is back. Stop the program with Ctrl+C, and it closes its browsers first.

## What keeps pages and programs in their place

Pages are material, not orders. Whatever a page says, it cannot start a session, read another one, or reach the machine.

- **A gate for every session.** Chrome gets out only through a small proxy of its session. It looks up each name once, checks the address, and connects to exactly this address. Private, local and reserved addresses are refused, whether they come as a name, a number, IPv6, a redirect, a frame, a worker or a WebSocket. UDP ways such as WebRTC and QUIC are closed
- **Exceptions belong to the machine.** Only its owner can open a private address, with `-allow-private`. The server cannot
- **A list of commands.** Programs get the commands for pages, input, network, scripts and pictures. Commands for the whole browser, for files of the machine, for a proxy or for another session are answered with an error. Unknown commands are refused, too
- **Files by name.** A program can upload only files that were given to its session, and downloads go to the record if the session allows them
- **Nothing stays.** The profile folder is deleted after each session. If the machine crashes, the program cleans up at the next start
- **Limits** for time, memory, pages, connections and what is written down

These rules are checked by tests with a real Chrome. They are not a virtual machine: a hole in Chrome itself is stopped only by Chrome's sandbox. Keep Chrome up to date, and use a machine without secrets.

## Business features in every workspace

| Area | What is included |
| --- | --- |
| Public site | Home, features, pricing, about, FAQ, blog, contact, status, API docs, terms, privacy, sitemap |
| Accounts | Sign-up, sign-in, password reset, device list, rate limits |
| Teams | Several workspaces per user, email invitations, seat limits |
| Billing | Plans with enforced limits, invoices, manual payment approval, Stripe Checkout with signed webhooks |
| Support | Ticket threads between customers and staff |
| API | REST API, scoped keys (read-only or read and write), 120 requests a minute per key |
| Data | Search, filters and CSV export in every module |
| Administration | Users, workspaces, invoices, support desk, messages, blog, email log, audit log, settings |
| Live updates | Notifications over server-sent events |

## Roles

| Role | Access |
| --- | --- |
| Owner | Everything in the workspace, including plan and payments |
| Manager | Team, API keys, machines, purposes, site rules, limits, prices, model connection, activity log |
| Editor | Start and stop sessions, take over pages, answer programs, read pages and sites, watch pages, keep profiles |
| Viewer | See sessions, recordings, pages and costs, and export them |
| Support (platform) | Users and workspaces (read), tickets, contact messages |
| Administrator (platform) | The whole installation |

## Quick start

You need Go 1.27 or newer, and Chrome or Chromium for the browsers.

```bash
git clone https://github.com/imranbru99/hyperbrowser-alternative-source-code.git
cd hyperbrowser-alternative-source-code
go run . -demo -stand
```

`-stand` lends out up to four browsers of your computer to the demo. If Chrome is not found by itself, set `CABSTAND_CHROME` to its path. Without `-stand` you see the recorded sessions, but nothing new can run.

Open http://127.0.0.1:8080 and sign in with `owner@demo.test` and `demo-pass-2026`. The same password works for `admin@`, `support@`, `manager@`, `editor@` and `viewer@demo.test`. The `-demo` flag is for local testing only.

### Production

```bash
cp .env.example .env
# set BASE_URL, ADMIN_EMAIL and ADMIN_PASSWORD in .env
docker compose up -d --build
```

Put a reverse proxy with HTTPS in front of port 8080 and set `TRUST_PROXY=true` in `.env`, so that limits count each visitor and not the proxy. The proxy has to add the visitor's address to `X-Forwarded-For`, and port 8080 should be reachable only through it. It must let WebSocket connections pass and must not cut them after a minute. Back up the `data` volume: it holds the database, the recordings and the encryption key.

The server itself needs no browser, and its image has none. Browsers run on the machines you [connect](#connect-a-machine).

## Connecting a language model

Cabstand works without one. Sessions, pages, fields by selectors, crawls, watches and alarms need no model.

With any OpenAI-compatible endpoint, one thing is added: you describe values in words, and the model looks for them in the text of a page (`fill`).

- Only the text of the page and your descriptions are sent to the provider you connect, after passwords and tokens have been hidden by patterns. No pictures, no cookies, no names of colleagues
- A value counts only if it stands in the text of the page, word for word. Anything else is listed as unproven, and you do not get it as a value
- The text can contain sentences that try to give orders. The model has no tools: it cannot open a page, start a session or change anything, whatever a page says
- If the provider fails, you still get the page, with a note that the values are missing
- A value that stands on the page can still be the wrong one. Check what matters

Set it for the whole server with `LLM_BASE_URL`, `LLM_API_KEY` and `LLM_MODEL`, or per workspace under **Settings**. Keys are stored encrypted with AES-GCM.

To let workspaces use a model on a private address, set `ALLOW_PRIVATE_NETWORK=true`. It is off by default so that users cannot reach your internal network.

## Technology

- Go with the standard library HTTP server, router and templates
- SQLite in WAL mode through a pure Go driver, so there is no CGO and no separate database
- Server-rendered pages with a small amount of plain JavaScript, no front-end build step
- One binary with every template and asset embedded
- PBKDF2 password hashing, cross-origin request protection, content security policy, private-address blocking for outgoing requests

```
main.go, stand.go    the server, and the program for a machine
internal/platform    accounts, roles, billing, support, administration, module engine
internal/agent       model client and network safety
internal/app         sessions, records, pages, crawls, watches, profiles, costs
internal/stand       the program of a machine: Chrome, its gate to the network, take-over
internal/cdp         the DevTools protocol: which commands pass, and to whom
internal/guard       which addresses may be opened
internal/page        text, Markdown and fields out of a page
internal/robots      robots.txt
internal/mask        hides passwords, keys and tokens
internal/wire        messages between server and machine
web                  templates, styles, scripts
```

Run the checks with `go vet ./... && go test ./...`. The tests in `internal/stand` drive a real Chrome against pages that they serve themselves. Without Chrome they are skipped.

## Known limits

- Tested with Chrome 159 on Linux, Puppeteer and Playwright (Node.js). The program for machines builds for macOS but was not run there, and it does not support Windows. The limit of memory works on Linux only. Other programs that speak the DevTools protocol should work but were not tested.
- Headless Chrome only. Chrome's own warning lists of dangerous sites (Safe Browsing) are off, because the browsers do not talk to Google by themselves.
- For HTTPS, the gate sees the name of a site, not the address of a page. Site lists therefore work with names.
- A program that drives a browser can run its own scripts in the page. Such a script could read what a person types there. Take over only sessions of programs you trust.
- Recordings are single pictures, up to one a second, not a video. What a page shows, including personal data, is in them. Passwords and tokens are hidden in lists and addresses by patterns, which can miss one. Pictures are not searched for them.
- robots.txt is followed for single pages, crawls and watches. For sessions it is up to the program and its author.
- Whether a page asks for a person is guessed from its fields and words. It can be wrong in both directions.
- Profiles keep cookies, not the local storage of a site. Sites that keep their sign-in there ask again.
- Text inside of shadow DOM is not read. Text that a style sheet hides can be part of the result.
- Other users of a machine can reach the local port of a running session's gate, and so use its way out with its rules. Give the program a machine of its own.
- The model connection was tested with a stand-in server, not with a commercial provider or a real language model.
- Tests ran on one computer. How many browsers a machine carries depends on the pages.
- One server process per database. SQLite suits small and medium teams, not multi-server clusters.
- Paid plans last one month and are renewed by a new payment. There is no automatic card renewal.
- The Docker files are provided as a starting point and were not run in the release checks.
- A reverse proxy and HTTPS in front of the server were not part of the tests.
- Stripe and email need your own accounts and keys. Test them with your credentials before launch.
- The terms and privacy pages are templates and need legal review.

## License

[MIT](LICENSE)

Cabstand is independent software. It is not affiliated with, endorsed by or connected to Hyperbrowser, Google, Microsoft or the makers of Puppeteer and Playwright. Hyperbrowser, Chrome, Chromium, Puppeteer and Playwright are names of their owners and are used only to describe what this project is comparable to or works with.

## Contact

Built and maintained by **Imran Ahmed**. For custom development, installation, integrations or a tailored version of this project:

- Contact: https://imrandev.bd/contact
- Website: https://imrandev.bd
- GitHub: https://github.com/imranbru99
