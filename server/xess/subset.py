"""Run with the path to Xe/x/xess/static and fonttools with Brotli support."""
from pathlib import Path
import sys

from fontTools import subset
from fontTools.ttLib import TTFont
from fontTools.varLib.instancer import instantiateVariableFont

for name, weight in (("podkova", 600), ("schibsted-grotesk-latin", 400), ("iosevka-curly", None)):
    font = TTFont(Path(sys.argv[1]) / (name + ".woff2"))
    if weight:
        instantiateVariableFont(font, {"wght": weight}, inplace=True)
    options = subset.Options()
    options.name_IDs += [13, 14]
    glyphs = subset.Subsetter(options)
    glyphs.populate(unicodes=range(32, 127))
    glyphs.subset(font)
    font.save(Path(__file__).with_name(name + ".woff2"))
