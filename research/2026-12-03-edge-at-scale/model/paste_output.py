#!/usr/bin/env python3
"""Runs model.py and pastes its output into evidence/03-growth-model.md.

    python3 paste_output.py

The write-up holds blocks of the form

    <!-- model: ARGUMENTS -->
    ...
    <!-- /model -->

Each block is replaced by what `python3 model.py ARGUMENTS` prints, so no
table in the write-up is typed by hand. The same output is saved under
output/.
"""

import os
import re
import shlex
import subprocess
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
DOC = os.path.join(HERE, "..", "evidence", "03-growth-model.md")
BLOCK = re.compile(r"^<!-- model:([^\n]*?) -->\n.*?^<!-- /model -->", re.S | re.M)


def run(match):
    args = shlex.split(match.group(1))
    out = subprocess.run([sys.executable, os.path.join(HERE, "model.py"), *args],
                         check=True, capture_output=True, text=True).stdout
    name = "-".join(a.lstrip("-").replace("=", "-") for a in args) or "expected"
    os.makedirs(os.path.join(HERE, "output"), exist_ok=True)
    with open(os.path.join(HERE, "output", name + ".md"), "w", encoding="utf-8") as f:
        f.write(out)
    return f"<!-- model:{match.group(1)} -->\n{out}<!-- /model -->"


with open(DOC, encoding="utf-8") as f:
    text = f.read()
new, count = BLOCK.subn(run, text)
with open(DOC, "w", encoding="utf-8") as f:
    f.write(new)
print(f"pasted {count} model runs into {os.path.normpath(DOC)}")
