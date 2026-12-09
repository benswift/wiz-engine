# The dancecard: what /wiz briefs from. Open tasks by owner (the user's
# first), past deliveries still to wrap up, live enquiries, deliveries and
# calendar events coming up, and the past week's mail by thread.
#
# Arguments (wiz run lx dancecard name=value...):
#   ahead  days ahead for deliveries and events (default 42)
#   back   days back for mail (default 7)
#   mail   "false" for only a count of the threads, as the session brief shows
#   today  the date to brief for, YYYY-MM-DD

AHEAD_DAYS = 42
BACK_DAYS = 7

# An enquiry stays a lead while it or a record linking to it is dated within
# this many days, or while its start date is still ahead.
LEAD_DAYS = 90

# A past delivery is listed to wrap up for this many days after it ends.
WRAP_DAYS = 60

# The record types the briefing reads, besides events and mail.
RECORD_TYPES = ["person", "org", "delivery", "task", "project", "note", "doc"]

# Calendar busy states worth showing beside an event.
SHOWN_BUSY = ["free", "tentative", "out of office"]

DIGITS = "0123456789"

def parse_day(s):
    return time.parse_time(s + "T00:00:00Z")

def shift(day, days):
    return (parse_day(day) + time.parse_duration("%dh" % (24 * days))).format("2006-01-02")

def iso_date(s):
    """The first YYYY-MM-DD in s, or ""."""
    for i in range(len(s) - 9):
        c = s[i:i + 10]
        if c[4] == "-" and c[7] == "-" and all([c[j] in DIGITS for j in [0, 1, 2, 3, 5, 6, 8, 9]]):
            return c
    return ""

def weekday(s):
    """A date or timestamp as "2026-10-23 Fri"."""
    d = iso_date(s)
    if not d:
        return s
    return parse_day(d).format("2006-01-02 Mon")

def count(n, noun):
    return "1 " + noun if n == 1 else "%d %ss" % (n, noun)

def quoted(s):
    return '"' + s.replace("\\", "\\\\").replace('"', '\\"') + '"'

def strings_of(v):
    """Every non-empty text in a field, which may be one value or a list."""
    if type(v) == "string":
        v = v.strip()
        return [v] if v else []
    if type(v) == "list":
        out = []
        for e in v:
            out += strings_of(e)
        return out
    if type(v) == "dict":
        out = []
        for e in v.values():
            out += strings_of(e)
        return out
    return []

def text(rec, key):
    v = rec.get(key)
    if v == None:
        return ""
    if type(v) == "string":
        return v.strip()
    return str(v)

def targets(s):
    """The targets of the wiki-links in s."""
    out = []
    rest = s
    while "[[" in rest:
        start = rest.index("[[") + 2
        if "]]" not in rest[start:]:
            break
        end = rest.index("]]", start)
        target = rest[start:end].split("|")[0].split("#")[0].strip()
        if target:
            out.append(target)
        rest = rest[end + 2:]
    return out

def link_name(path):
    return path[:-3] if path.endswith(".md") else path

def basename(path):
    return path.split("/")[-1]

def main(ctx):
    today = ctx.args.get("today", ctx.today)
    ahead = int(ctx.args.get("ahead", AHEAD_DAYS))
    back = int(ctx.args.get("back", BACK_DAYS))
    full = ctx.args.get("mail", "true") != "false"

    records = ctx.query("type in %s" % json.encode(RECORD_TYPES))
    titles = {}
    for r in records:
        if r["title"]:
            titles[link_name(r["path"])] = r["title"]

    def name(link):
        found = targets(link)
        if not found:
            return link
        return titles.get(found[0], found[0])

    me = ctx.me.strip().lower()
    self = ""
    for r in records:
        if r["type"] != "person" or not me:
            continue
        for n in strings_of(r.get("aliases")) + [titles.get(link_name(r["path"]), "")]:
            if n.strip().lower() == me:
                self = link_name(r["path"])

    out = ["today: %s\n" % weekday(today)]
    if self:
        out.append("you: %s (%s)\n" % (titles[self], self))
    out.append(tasks_section(records, today, self, name))
    out.append(wrap_up_section(records, today, name))
    out.append(leads_section(records, today, ahead, name))
    out.append(coming_up_section(ctx, records, today, ahead, name))
    out.append(mail_section(ctx, records, today, back, full))
    return "".join(out)

def tasks_section(records, today, self, name):
    tasks = []
    for r in records:
        if r["type"] != "task" or text(r, "status") in ["done", "cancelled"]:
            continue
        found = targets(text(r, "agent"))
        owner = found[0] if found else ""
        tasks.append((r, owner, text(r, "due_date")))

    def rank(owner):
        if owner == self:
            return 0
        if owner == "":
            return 2
        return 1

    # The user's own tasks first, then others' by owner, then unassigned;
    # within each, by due date, undated last.
    tasks = sorted(tasks, key = lambda t: (rank(t[1]), t[1], 1 if t[2] == "" else 0, t[2], t[0]["path"]))

    out = ["\n# Tasks\n"]
    if not tasks:
        out.append("none open\n")
    owner = None
    for r, who, due in tasks:
        if who != owner:
            owner = who
            if owner == "":
                out.append("\n## Unassigned\n")
            elif owner == self:
                out.append("\n## %s (you)\n" % name("[[" + owner + "]]"))
            else:
                out.append("\n## %s\n" % name("[[" + owner + "]]"))
        when = "undated"
        if iso_date(due) == due and due:
            when = "due " + weekday(due)
            days = int((parse_day(today) - parse_day(due)).hours / 24)
            if days > 0:
                when = "%s, %s overdue" % (when, count(days, "day"))
        line = "- %s (%s" % (r["title"], when)
        asked = text(r, "requested_by")
        if asked and asked != text(r, "agent"):
            line += "; asked by " + name(asked)
        if text(r, "delivery"):
            line += "; delivery: " + name(text(r, "delivery"))
        out.append(line + ") " + r["path"] + "\n")
    return "".join(out)

def wrap_up_section(records, today, name):
    """Deliveries whose dates have passed but are still an enquiry or
    confirmed: each was delivered or cancelled, and its record should say
    which, with the attendance, revenue and cost where they're known."""
    since = shift(today, -WRAP_DAYS)
    items = []
    for r in records:
        start, end = text(r, "start_date"), text(r, "end_date")
        if r["type"] != "delivery" or text(r, "status") not in ["enquiry", "confirmed"] or not start:
            continue
        if max(start, end) >= today or max(start, end) < since:
            continue
        parts = ["%s: %s" % (weekday(start), quoted(r["title"])), text(r, "status")]
        if text(r, "organizer"):
            parts.append("client " + name(text(r, "organizer")))
        presenters = [name(p) for p in strings_of(r.get("performer"))]
        if presenters:
            parts.append("presenters " + ", ".join(presenters))
        items.append((start, "- " + "; ".join(parts) + " " + r["path"]))
    items = sorted(items, key = lambda i: i[0], reverse = True)

    out = ["\n# To wrap up (deliveries since %s not yet marked delivered or cancelled)\n" % weekday(since)]
    if not items:
        out.append("none\n")
    for _, line in items:
        out.append(line + "\n")
    return "".join(out)

def leads_section(records, today, ahead, name):
    since = shift(today, -LEAD_DAYS)
    last = shift(today, ahead)
    linkers = {}
    for r in records:
        for s in strings_of({k: v for k, v in r.items() if k not in ["vault", "path", "type", "title", "body"]}):
            for t in targets(s):
                paths = linkers.setdefault(t, [])
                if r["path"] not in paths:
                    paths.append(r["path"])

    leads = []
    for r in records:
        if r["type"] != "delivery" or text(r, "status") != "enquiry":
            continue
        start, end = text(r, "start_date"), text(r, "end_date")
        if start and start <= last and max(start, end) >= today:
            continue  # Coming up shows it
        first = iso_date(basename(r["path"]))
        latest = first
        linked = sorted(linkers.get(link_name(r["path"]), []))
        for p in linked:
            d = iso_date(basename(p))
            if d <= today:
                latest = max(latest, d)
        if latest < since and start <= last:
            continue
        parts = [quoted(r["title"])]
        if text(r, "organizer"):
            parts.append("client " + name(text(r, "organizer")))
        if first:
            parts.append("first enquiry " + weekday(first))
        if latest != first:
            parts.append("latest " + weekday(latest))
        if start:
            parts.append("starts " + weekday(start))
        if linked:
            parts.append("linked from " + ", ".join(linked))
        leads.append((latest, "- " + "; ".join(parts) + " " + r["path"]))
    leads = sorted(leads, key = lambda l: l[0], reverse = True)

    out = ["\n# Leads (enquiries active since %s or starting after %s)\n" % (weekday(since), weekday(last))]
    if not leads:
        out.append("none\n")
    for _, line in leads:
        out.append(line + "\n")
    return "".join(out)

def event_line(e):
    """An event as the calendar has always shown it."""
    start, end = text(e, "start_date"), text(e, "end_date")
    if e.get("all_day"):
        when = weekday(start)
        if end and iso_date(end) > iso_date(start):
            when += " to " + weekday(end)
        when += " (all day)"
    else:
        when = weekday(start) + " " + start[11:16] + "–"
        if iso_date(end) == iso_date(start):
            when += end[11:16]
        else:
            when += weekday(end) + " " + end[11:16]
    parts = [when, e["title"] or "(no title)"]
    if text(e, "location"):
        parts.append(text(e, "location"))
    line = " · ".join(parts)
    if text(e, "busy") in SHOWN_BUSY:
        line += " (%s)" % text(e, "busy")
    return line

def coming_up_section(ctx, records, today, ahead, name):
    last = shift(today, ahead)

    def in_window(start, end):
        if end == "" or end < start:
            end = start
        return start != "" and start <= last and end >= today

    items = []
    for r in records:
        start, end = text(r, "start_date"), text(r, "end_date")
        if r["type"] != "delivery" or text(r, "status") == "cancelled" or not in_window(start, end):
            continue
        when = weekday(start)
        if end and end != start:
            when += " to " + weekday(end)
        parts = ["%s: delivery %s" % (when, quoted(r["title"]))]
        if text(r, "status"):
            parts.append(text(r, "status"))
        if text(r, "organizer"):
            parts.append("client " + name(text(r, "organizer")))
        presenters = [name(p) for p in strings_of(r.get("performer"))]
        if presenters:
            parts.append("presenters " + ", ".join(presenters))
        if text(r, "location"):
            parts.append("at " + text(r, "location"))
        items.append((start, "- " + "; ".join(parts) + " " + r["path"]))

    events = ctx.query('type == "event"')
    lines = sorted([(text(e, "start_date"), event_line(e), e) for e in events], key = lambda x: (x[0], x[1]))
    for start, line, e in lines:
        first, final = iso_date(start), iso_date(text(e, "end_date"))
        if in_window(first, final):
            items.append((first, "- event " + line))
    items = sorted(items, key = lambda i: i[0])

    out = ["\n# Coming up (to %s)\n" % weekday(last)]
    if not events:
        out.append("no calendar: there are no event records yet\n")
    if not items:
        out.append("nothing\n")
    for _, line in items:
        out.append(line + "\n")
    return "".join(out)

REPLY_PREFIXES = ["re", "fwd", "fw", "aw", "wg"]

def thread_subject(s):
    """A subject without its reply and forward prefixes, for threading."""
    rest = s
    for _ in range(len(s)):
        t = rest.lstrip()
        stripped = False
        for p in REPLY_PREFIXES:
            if t.lower().startswith(p) and t[len(p):].lstrip().startswith(":"):
                rest = t[len(p):].lstrip()[1:]
                stripped = True
                break
        if not stripped:
            break
    return rest.strip().lower()

def sender_name(s):
    """The display name of an address like "Ann Lee <ann@x.org>"."""
    if "<" in s:
        n = s.split("<")[0].strip()
        if n:
            return n.strip('"')
    return s.strip("<> ")

def mail_section(ctx, records, today, back, full):
    first = shift(today, -back)
    msgs = []
    for m in ctx.query('type == "mail"'):
        d = iso_date(basename(m["path"]))
        if d < first or d > today:
            continue
        msgs.append(struct(
            path = m["path"],
            date = text(m, "date_sent"),
            subject = m["title"],
            sender = sender_name(text(m, "sender")),
            id = text(m, "message_id"),
            reply_to = text(m, "in_reply_to"),
            snippet = text(m, "summary"),
        ))

    # Threads join replies to what they answer, and messages sharing a subject.
    parent = list(range(len(msgs)))

    def find(i):
        root = i
        while parent[root] != root:
            root = parent[root]
        while parent[i] != root:
            parent[i], i = root, parent[i]
        return root

    by_key = {}
    for i, m in enumerate(msgs):
        keys = ["id:" + k for k in [m.id, m.reply_to] if k]
        subject = thread_subject(m.subject)
        if subject:
            keys.append("subject:" + subject)
        for key in keys:
            if key in by_key:
                parent[find(i)] = find(by_key[key])
            else:
                by_key[key] = i
    threads = {}
    for i, m in enumerate(msgs):
        threads.setdefault(find(i), []).append(m)
    groups = sorted([sorted(t, key = lambda m: m.date, reverse = True) for t in threads.values()], key = lambda t: t[0].date, reverse = True)

    if not full:
        return "\n# Mail\n%s since %s; /wiz shows them\n" % (count(len(groups), "thread"), weekday(first))
    out = ["\n# Mail since %s, newest first\n" % weekday(first)]
    if not groups:
        out.append("none\n")
    for t in groups:
        cited = []
        for r in records:
            sources = strings_of(r.get("source"))
            if [m for m in t if m.id and m.id in sources]:
                cited.append(r["path"])
        head = "\n## %s (%s" % (t[-1].subject, count(len(t), "message"))
        if cited:
            head += "; in wiz: " + ", ".join(cited)
        out.append(head + ")\n")
        for m in t:
            out.append("- %s from %s: %s %s\n" % (weekday(m.date), m.sender, m.snippet, m.path))
    return "".join(out)
