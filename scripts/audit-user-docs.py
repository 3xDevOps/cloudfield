"""Check the task guides and the catalog used by the website."""
import json
import re
import sys
from pathlib import Path
from urllib.parse import unquote, urlsplit

root = Path("user-docs")
catalog = json.loads((root / "catalog.json").read_text())
errors = []
files = set()
slugs = set()
orders = set()
citation = re.compile(r"\b[\w.-]+\.[a-zA-Z0-9]+:\d+|#L\d+\b")
internal = re.compile(
    r"\b(harness(?:es)?|adapters?|tool snapshots?|wake delivery|"
    r"cloudfield-internal|cloudfield-internal|CLO-\d+)\b", re.I
)
link = re.compile(r"\]\(\s*<?([^\s)>]+)|^\s{0,3}\[[^\]]+\]:\s*<?([^\s>]+)", re.M)


def check_link(page, href):
    url = urlsplit(href)
    if url.scheme or url.netloc:
        return
    target = page.parent / unquote(url.path) if url.path else page
    if not target.resolve().is_relative_to(Path.cwd()) or not target.is_file():
        errors.append(f"{page}: broken local link {href}")
    elif url.fragment and target.suffix == ".md":
        headings = re.findall(r"^#{1,6}\s+(.+)$", target.read_text(), re.M)
        ids = {re.sub(r"[^\w -]", "", h.lower()).replace(" ", "-") for h in headings}
        if unquote(url.fragment) not in ids:
            errors.append(f"{page}: missing heading {href}")


if not re.fullmatch(r"v\d+\.\d+\.\d+", catalog["release"]):
    errors.append("catalog.json: expected a tested release such as v0.11.0")

for guide in catalog["guides"]:
    page = root / guide["file"]
    slug, order, cap = guide["slug"], guide["order"], guide["wordCap"]
    if page in files or slug in slugs or order in orders:
        errors.append(f"{page}: duplicate file, slug or order in catalog.json")
    files.add(page)
    slugs.add(slug)
    orders.add(order)
    if not re.fullmatch(r"[a-z0-9-]+", slug) or not 0 < cap <= 1200:
        errors.append(f"{page}: invalid slug or word cap")
    if page.parent != root or page.suffix != ".md" or not page.is_file():
        errors.append(f"{page}: missing guide")
        continue
    if slug == "quickstart":
        source = Path("docs/quickstart.md")
        if guide.get("source") != str(source) or page.read_text().strip() != f"[Start your first Cloudfield session](../{source})":
            errors.append(f"{page}: link to the embedded guide at {source}")
        page = source
    text = page.read_text()
    count = len(text.split())
    if count > cap:
        errors.append(f"{page}: {count} words, limit {cap}, cut {count - cap}")
    for match in link.finditer(text):
        check_link(page, match[1] or match[2])
    for number, line in enumerate(text.splitlines(), 1):
        if citation.search(line) or internal.search(link.sub("", line)):
            errors.append(f"{page}:{number}: remove source citations or internal terms: {line}")

for page in sorted(set(root.rglob("*.md")) - files):
    errors.append(f"{page}: unlisted guide, add it to user-docs/catalog.json")

for error in errors:
    print(error, file=sys.stderr)
sys.exit(bool(errors))
