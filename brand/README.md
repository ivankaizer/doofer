# Brand

The icon is a light keycap with an orange "d"; the logo is that key as the
first letter of "doofer". Letters are outlines of Bricolage Grotesque
ExtraBold (SIL Open Font License), so nothing depends on an installed font.

| File | Use |
| --- | --- |
| `icon.png`, `icon@2x.png` | 256 and 512 px square, for Home Assistant's brands |
| `logo.png`, `logo@2x.png` | 128 and 256 px high, dark text, light backgrounds |
| `dark_logo.png`, `dark_logo@2x.png` | the same with light text, dark backgrounds |
| `*.svg` | the sources |

Colours: orange `#FF5A1F`, key `#C9CFD8` and `#F7F8FA`, ink `#1B2230`
(`#ECEEF2` on dark).

Rebuild with `python build.py BricolageGrotesque[opsz,wdth,wght].ttf .`
(needs `fonttools` and `resvg-py`).
