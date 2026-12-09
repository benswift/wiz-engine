# Calendar events from today on that look like deliveries but that no
# delivery covers and no record links to. Run with wiz run lx
# unrecorded-deliveries [today=YYYY-MM-DD].

# Words in an event's title that mark it as a delivery, besides project names.
DELIVERY_WORDS = ["delivery", "workshop", "masterclass"]

def is_word_char(c):
    return c.isalnum()

def mentions(title, word):
    """Whether title has word in it, bounded by anything but letters and
    digits, ignoring case."""
    t, w = title.lower(), word.lower()
    start = 0
    for _ in range(len(t) + 1):
        i = t.find(w, start)
        if i < 0:
            return False
        before = i == 0 or not is_word_char(t[i - 1])
        after = i + len(w) == len(t) or not is_word_char(t[i + len(w)])
        if before and after:
            return True
        start = i + 1
    return False

def unrecorded(ctx, today):
    words = list(DELIVERY_WORDS)
    for p in ctx.query('type == "project"'):
        # Short names such as "LX" match too much.
        for n in (p.get("aliases") or []) + [p["title"]]:
            if len(n) > 3:
                words.append(n)
    spans = []
    for d in ctx.query('type == "delivery" && start_date != null'):
        spans.append((d["start_date"], d.get("end_date") or d["start_date"]))
    out = []
    for e in ctx.query('type == "event" && end_date >= "%s"' % today):
        first, last = e["start_date"][:10], e["end_date"][:10]
        if not [w for w in words if mentions(e["title"], w)]:
            continue
        if [s for s in spans if s[0] <= last and s[1] >= first]:
            continue
        if ctx.backlinks(e):
            continue
        out.append(e)
    return out

def main(ctx):
    today = ctx.args.get("today", ctx.today)
    found = unrecorded(ctx, today)
    if not found:
        return "No calendar entries look like unrecorded deliveries.\n"
    lines = []
    for e in sorted(found, key = lambda e: (e["start_date"], e["path"])):
        lines.append("- %s on %s: looks like a delivery, but no delivery covers that date and nothing links to it; add the delivery, or link [[%s]] from a record about it %s\n" % (
            e["title"],
            e["start_date"][:10],
            e["path"][:-3],
            e["path"],
        ))
    return "".join(lines)
