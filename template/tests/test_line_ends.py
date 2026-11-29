"""Every checkout of the application, Windows included, writes tracked text files with LF: its
.gitattributes holds the line that says so, so no test normalizes line ends."""

from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
LINE = "* text=auto eol=lf"


def has_line(text, line):
    return any(l.strip() == line for l in text.split("\n"))


def test_every_checkout_writes_text_with_lf():
    text = (ROOT / ".gitattributes").read_text(encoding="utf-8")
    assert has_line(text, LINE), f".gitattributes holds no line {LINE!r}: a Windows checkout writes CRLF"


def test_the_check_finds_the_line_and_refuses_a_weaker_one():
    assert has_line("# a comment\n" + LINE + "\n*.sh text eol=lf\n", LINE)
    for text in ("*.sh text eol=lf\n", "* text=auto\n", "# " + LINE + "\n", ""):
        assert not has_line(text, LINE), text
