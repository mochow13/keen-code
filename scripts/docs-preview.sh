#!/usr/bin/env bash
set -e

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
source "$SCRIPT_DIR/.venv/bin/activate"

cleanup() {
  rm -rf _docs mkdocs.yml site .cache
}
trap cleanup EXIT

export DYLD_FALLBACK_LIBRARY_PATH="${DYLD_FALLBACK_LIBRARY_PATH:+$DYLD_FALLBACK_LIBRARY_PATH:}/opt/homebrew/lib:/usr/local/lib"
pip show mkdocs-material pillow cairosvg &>/dev/null || pip install "mkdocs-material[imaging]"

mkdir -p _docs
cp README.md TOUR.md ROADMAP.md CHANGELOG.md CONTRIBUTING.md AGENTS.md index.md _docs/
cp _docs/README.md _docs/about.md
cp -r docs _docs/
cp -r blog _docs/
cp -r .ai-interactions _docs/ai-interactions
cp -r assets _docs/
cp .github/pages/extra.css _docs/
cp .github/pages/extra.js _docs/
cp .github/pages/home.css .github/pages/home.js _docs/
mkdir -p _docs/assets/fonts
for weight in Regular SemiBold Bold; do curl -fsSL -o "_docs/assets/fonts/MonaspaceArgonNF-$weight.woff2" "https://raw.githubusercontent.com/githubnext/monaspace/v1.400/fonts/Web%20Fonts/NerdFonts%20Web%20Fonts/Monaspace%20Argon/MonaspaceArgonNF-$weight.woff2"; done
sed -i '' 's/<div align="center">/<div align="center" markdown="1">/g' _docs/about.md
sed -i '' 's/\.ai-interactions\//ai-interactions\//g' _docs/about.md _docs/TOUR.md

python3 .github/pages/gen_nav.py _docs > mkdocs.yml

mkdocs serve
