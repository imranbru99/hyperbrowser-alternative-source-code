package app

import "github.com/imranbru99/hyperbrowser-alternative-source-code/internal/platform"

// Brand is the product description used on every page.
var Brand = platform.Brand{
	Name: "Cabstand", Tagline: "Browsers for your programs, on your own machines",
	Description: "Cabstand is a self-hosted house of browsers. Programs ask for one with a single call, drive it with Puppeteer or Playwright, and leave a record. People watch, take over when a page needs them, and see what every minute cost.",
	Repo:        "https://github.com/imranbru99/hyperbrowser-alternative-source-code",
	Features: []platform.Feature{
		{Icon: "cpu", Title: "Browsers on machines you own", Text: "One small program finds the installed Chrome or Chromium and connects outward to the server. No port is opened. Every session gets a browser of its own with an empty profile."},
		{Icon: "code", Title: "Your programs stay as they are", Text: "A session has a WebSocket address for the DevTools protocol. Puppeteer and Playwright connect to it with one changed line."},
		{Icon: "list", Title: "No browser without a purpose", Text: "Every session says what it is for, how long it may last, which sites it may open, and whether downloads are kept. A purpose has a person who answers for it."},
		{Icon: "users", Title: "A person takes over", Text: "Watch any session live. When a sign-in or a question comes up, the program asks, you take the page, and hand it back. What you type is not recorded."},
		{Icon: "play", Title: "A record you can replay", Text: "Pictures, commands, requests, console and errors on one time line. Passwords and tokens are hidden before anything leaves the machine."},
		{Icon: "file", Title: "Pages with one call", Text: "Clean text, Markdown, HTML, links, a picture, a PDF, or fields by selectors. A cache and a pause between two pages keep it polite."},
		{Icon: "globe", Title: "Crawls with a plan", Text: "See which pages would be read before the first one is. Limits, pace and robots.txt hold, and a site that asks for a pause gets one."},
		{Icon: "search", Title: "What was different last week", Text: "A watch keeps the states of a page and shows line by line what has come and gone. It tells you when a word appears or is missing."},
		{Icon: "key", Title: "Profiles that belong to somebody", Text: "Sign in once and lend the sign-in to a session. Profiles are encrypted, tied to their sites, have an owner and an end, and serve one session at a time."},
		{Icon: "shield", Title: "Walls that hold", Text: "Pages cannot reach your network, the machine or another session, neither by name nor by redirect, frame, worker or WebSocket. Dangerous commands of the protocol are refused."},
		{Icon: "chart", Title: "The meter runs", Text: "Browser minutes and their cost by purpose, key and machine. Limits for each key, a queue when all browsers are out, and an alarm before the budget is gone."},
		{Icon: "bolt", Title: "Works without a model", Text: "Nothing here needs a language model. If you connect one, it may do one thing: copy values you described out of the text of a page. Each value is checked against the text."},
	},
	FAQ: []platform.QA{
		{Q: "Do I need a language model?", A: "No. Sessions, pages, fields, crawls, watches and records are plain software. A connected model can fill in values that you describe, and values that do not stand in the text of the page are thrown away."},
		{Q: "How do my scripts connect?", A: "Ask for a session with one request. The answer has a WebSocket address. Give it to puppeteer.connect as browserWSEndpoint, or to chromium.connectOverCDP in Playwright. The rest of the script stays as it is, apart from a few commands that are refused; the documentation lists them."},
		{Q: "Does it get past bot checks?", A: "No, and it does not try. It says in its user agent what it is, solves no captchas, changes no addresses and hides no traces of automation. A page that wants a person is given to a person, or it is reported as such."},
		{Q: "Does it follow robots.txt?", A: "For single pages, crawls and watches, always, and there is no switch. It is not checked for sessions that your own program drives, because there you decide on every page yourself."},
		{Q: "Where do the browsers run?", A: "On any Linux machine or Mac with Chrome or Chromium installed. The program there connects to the server from the inside, so it works behind a firewall. Windows is not supported."},
		{Q: "What does a recording contain?", A: "Pictures, addresses, commands with their values shortened, requests, console messages and errors. Values of password fields, authorisation headers and what looks like a token are hidden on the machine already. While a person has the page, no picture is kept."},
		{Q: "Can a page reach my internal network?", A: "No. Every connection of a browser goes through a gate that looks the name up once, refuses private addresses and connects to exactly the address it has checked. If you want to test your own internal pages, the owner of the machine allows single names on that machine."},
		{Q: "What does a browser minute cost?", A: "Whatever your machine costs you. Enter a price for 100 minutes, and the costs are shown by purpose, key and machine. Every browser that starts counts at least one minute."},
		{Q: "What happens when a machine or the server restarts?", A: "Browsers stay open for 40 seconds without the server and go on when it returns; programs connect again. When a machine dies, its sessions are marked as lost after 45 seconds."},
		{Q: "Is it connected to Hyperbrowser?", A: "No. Cabstand is independent software. It shares the idea of browsers as something that programs can ask for, and is not made or endorsed by the company behind Hyperbrowser."},
	},
	Plans: []platform.Plan{
		{Key: "free", Name: "Hansom", Blurb: "For one machine and a few scripts.", Limits: map[string]int64{"machines": 1, "parallel": 3, "minutes": 1000, "seats": 3}, Perks: []string{"1 machine", "3 browsers at once", "1,000 browser minutes a month", "3 members"}},
		{Key: "team", Name: "Rank", Blurb: "For a team whose programs work every day.", Price: 3900, Limits: map[string]int64{"machines": 5, "parallel": 25, "minutes": 50000, "seats": 25}, Perks: []string{"5 machines", "25 browsers at once", "50,000 browser minutes a month", "25 members"}},
		{Key: "large", Name: "Fleet", Blurb: "For a house full of machines.", Price: 14900, Limits: map[string]int64{"machines": -1, "parallel": -1, "minutes": -1, "seats": -1}, Perks: []string{"Unlimited machines", "Unlimited browsers", "Unlimited browser minutes", "Unlimited members"}},
	},
	Nav: []platform.NavItem{
		{Href: "/app/sessions", Label: "Sessions", Icon: "play", Min: "viewer"}, {Href: "/app/waiting", Label: "Waiting for a person", Icon: "users", Min: "viewer"}, {Href: "/app/pages", Label: "Pages", Icon: "file", Min: "viewer"}, {Href: "/app/crawls", Label: "Crawls", Icon: "globe", Min: "viewer"}, {Href: "/app/watches", Label: "Watches", Icon: "clock", Min: "viewer"}, {Href: "/app/profiles", Label: "Profiles", Icon: "key", Min: "viewer"}, {Href: "/app/machines", Label: "Machines", Icon: "cpu", Min: "viewer"}, {Href: "/app/purposes", Label: "Purposes", Icon: "list", Min: "viewer"}, {Href: "/app/siterules", Label: "Site rules", Icon: "shield", Min: "viewer"}, {Href: "/app/numbers", Label: "Costs", Icon: "chart", Min: "viewer"}, {Href: "/app/limits", Label: "Limits", Icon: "gear", Min: "viewer"}, {Href: "/app/alarms", Label: "Alarms", Icon: "bell", Min: "viewer"},
	},
	Metrics: map[string]string{"minutes": "browser minutes"},
	About: []string{
		"Sooner or later a company has a dozen scripts that need a browser. One checks the shop every night, one fetches invoices, one takes pictures for the manual. Each has its own Chrome on some machine, each fails in its own way, and nobody knows how many are still open.",
		"Cabstand puts them on one rank. A cabstand is the place where cabs wait: you say where you want to go, you get the next free one, the meter runs, and there is a book with every trip. Your scripts get a browser the same way. And when a page wants to talk to a person, there is one who can take the wheel.",
	},
	DocsIntro: "Ask for browsers, connect your programs, fetch single pages and read the records. Approving, signing in and setting limits is done by people in the browser.",
	Post: platform.Post{
		Title:   "The script that ran for nine days: five habits for programs with a browser",
		Summary: "Why browser scripts fail quietly, and what to write down before the first line of code.",
		Body: `A script that uses a browser has a talent that other programs lack: it can fail and look busy. The page has changed, the button is gone, and the script waits. It waited for nine days once, with 41 open windows, until the machine had no memory left for anything else. Nobody had noticed, because nobody had been told what to notice.

None of the five habits below needs a special tool. They need a decision before the first line is written.

Give it an end. Decide how long the job may take on a bad day, and close the browser at that moment, whatever it is doing. A job that normally needs two minutes gets ten. Without an end, a waiting script is the same as a working one.

Write down what it is for, and who will be asked. "Invoices, monthly, Mira in accounting" is enough. In a year somebody will find this script and will want to know whether it can be switched off. The one sentence saves them a week of asking around.

List the sites it may open. Most scripts need two or three. When a page suddenly leads somewhere else, you want the script to stop there, not to follow with your cookies in its pocket.

Keep pictures, not only errors. "Element not found" says very little. A picture of the moment shows a banner for the summer sale, right on top of the button. That is the difference between an hour of guessing and a repair in five minutes.

Leave the door to a person open. Sites ask questions: a new device, a code from a letter, terms that have changed. The wrong answer is a trick to get past the question. The right one is to stop, tell somebody, and let that person answer. It happens a few times a year, and it takes a minute.

And one more, for the sites you visit: be a guest. Say who you are, read the note at the door that is called robots.txt, and do not ring twice in the same second. Those who run the site are people with a machine that has to last, exactly like you.`,
	},
}
