"""Pack the numbered PNG/APNG system faces for go:embed. Maintainer use only."""
import argparse
from pathlib import Path
import re
import zipfile

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("directory", type=Path, help="directory containing s<number>.png")
args = parser.parse_args()
images = sorted(p for p in args.directory.glob("s*.png")
                if not p.is_symlink() and re.fullmatch(r"s(0|[1-9][0-9]{0,4})\.png", p.name))
if not images:
    parser.error("No system faces found")
target = Path(__file__).resolve().parents[1] / "pkg/msgconv/qqfaces/faces.zip"
target.parent.mkdir(exist_ok=True)
with zipfile.ZipFile(target, "w") as archive:
    for path in images:
        data = path.read_bytes()
        if not data.startswith(b"\x89PNG\r\n\x1a\n"):
            raise ValueError(path.name)
        archive.writestr(zipfile.ZipInfo(path.name), data)
print(f"Packed {len(images)} system faces")
