"""Copy QQ system faces into the Pylon data directory. Prefer animated PNGs."""
import argparse
from pathlib import Path
import re
import shutil

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("sysface_res", type=Path)
parser.add_argument("--dest", type=Path, default=Path("data/qq-faces"))
args = parser.parse_args()
files = {}
for kind in ("static", "apng"):
    for image in (args.sysface_res / kind).glob("s*.png"):
        if image.is_symlink() or not re.fullmatch(r"s[0-9]+\.png", image.name):
            continue
        with image.open("rb") as src:
            if src.read(8) == b"\x89PNG\r\n\x1a\n":
                files[image.name] = image
if not files:
    parser.error("找不到有效的 QQ 表情，请指定包含 static 或 apng 的 sysface_res 目录")
args.dest.mkdir(parents=True, exist_ok=True)
for name, image in files.items():
    shutil.copyfile(image, args.dest / name)
    (args.dest / name).chmod(0o644)
print(f"已导入 {len(files)} 个表情到 {args.dest}")
