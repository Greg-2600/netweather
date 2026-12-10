# Third party notices

This repository bundles the following third party asset.

## flag-icons

| Field | Value |
|---|---|
| Project | flag-icons |
| Version | 7.6.0 |
| Source | <https://github.com/lipis/flag-icons> |
| Licence | MIT |
| Copyright | Panayiotis Lipiridis |

The flag artwork is from the flag-icons project. The bundled 4x3 SVG files live
in `internal/web/flags/` and are served by the application at `/flag/{cc}.svg`.
The upstream licence text is kept beside them in
`internal/web/flags/LICENSE-flag-icons.txt`.

### MIT License

Copyright (c) 2013 Panayiotis Lipiridis

Permission is hereby granted, free of charge, to any person obtaining a copy of
this software and associated documentation files (the "Software"), to deal in
the Software without restriction, including without limitation the rights to
use, copy, modify, merge, publish, distribute, sublicense, and/or sell copies
of the Software, and to permit persons to whom the Software is furnished to do
so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.

## US state flags (Wikimedia Commons)

The 50 state flags and the District of Columbia flag were downloaded from
Wikimedia Commons and optimized with SVGO. Some complex seals were simplified
during optimization. The files use the `us-xx` stem in `internal/web/flags/`
and are served by the same `/flag/{code}.svg` route as the country flags.

| Code | Commons file | Licence |
|---|---|---|
| `us-al` | [Flag of Alabama.svg](https://commons.wikimedia.org/wiki/File:Flag_of_Alabama.svg) | Public domain |
| `us-ak` | [Flag of Alaska.svg](https://commons.wikimedia.org/wiki/File:Flag_of_Alaska.svg) | Public domain |
| `us-az` | [Flag of Arizona.svg](https://commons.wikimedia.org/wiki/File:Flag_of_Arizona.svg) | Public domain |
| `us-ar` | [Flag of Arkansas.svg](https://commons.wikimedia.org/wiki/File:Flag_of_Arkansas.svg) | Public domain |
| `us-ca` | [Flag of California.svg](https://commons.wikimedia.org/wiki/File:Flag_of_California.svg) | Public domain |
| `us-co` | [Flag of Colorado.svg](https://commons.wikimedia.org/wiki/File:Flag_of_Colorado.svg) | Public domain |
| `us-ct` | [Flag of Connecticut.svg](https://commons.wikimedia.org/wiki/File:Flag_of_Connecticut.svg) | Public domain |
| `us-de` | [Flag of Delaware.svg](https://commons.wikimedia.org/wiki/File:Flag_of_Delaware.svg) | Public domain |
| `us-dc` | [Flag of Washington, D.C.svg](https://commons.wikimedia.org/wiki/File:Flag_of_Washington,_D.C.svg) | Public domain |
| `us-fl` | [Flag of Florida.svg](https://commons.wikimedia.org/wiki/File:Flag_of_Florida.svg) | Public domain |
| `us-ga` | [Flag of Georgia (U.S. state).svg](https://commons.wikimedia.org/wiki/File:Flag_of_Georgia_(U.S._state).svg) | Public domain |
| `us-hi` | [Flag of Hawaii.svg](https://commons.wikimedia.org/wiki/File:Flag_of_Hawaii.svg) | Public domain |
| `us-id` | [Flag of Idaho.svg](https://commons.wikimedia.org/wiki/File:Flag_of_Idaho.svg) | Public domain |
| `us-il` | [Flag of Illinois.svg](https://commons.wikimedia.org/wiki/File:Flag_of_Illinois.svg) | Public domain |
| `us-in` | [Flag of Indiana.svg](https://commons.wikimedia.org/wiki/File:Flag_of_Indiana.svg) | Public domain |
| `us-ia` | [Flag of Iowa.svg](https://commons.wikimedia.org/wiki/File:Flag_of_Iowa.svg) | Public domain |
| `us-ks` | [Flag of Kansas.svg](https://commons.wikimedia.org/wiki/File:Flag_of_Kansas.svg) | Public domain |
| `us-ky` | [Flag of Kentucky.svg](https://commons.wikimedia.org/wiki/File:Flag_of_Kentucky.svg) | Public domain |
| `us-la` | [Flag of Louisiana.svg](https://commons.wikimedia.org/wiki/File:Flag_of_Louisiana.svg) | Public domain |
| `us-me` | [Flag of Maine.svg](https://commons.wikimedia.org/wiki/File:Flag_of_Maine.svg) | Public domain |
| `us-md` | [Flag of Maryland.svg](https://commons.wikimedia.org/wiki/File:Flag_of_Maryland.svg) | Public domain |
| `us-ma` | [Flag of Massachusetts.svg](https://commons.wikimedia.org/wiki/File:Flag_of_Massachusetts.svg) | Public domain |
| `us-mi` | [Flag of Michigan.svg](https://commons.wikimedia.org/wiki/File:Flag_of_Michigan.svg) | Public domain |
| `us-mn` | [Flag of Minnesota.svg](https://commons.wikimedia.org/wiki/File:Flag_of_Minnesota.svg) | Public domain |
| `us-ms` | [Flag of Mississippi.svg](https://commons.wikimedia.org/wiki/File:Flag_of_Mississippi.svg) | Copyrighted free use |
| `us-mo` | [Flag of Missouri.svg](https://commons.wikimedia.org/wiki/File:Flag_of_Missouri.svg) | Public domain |
| `us-mt` | [Flag of Montana.svg](https://commons.wikimedia.org/wiki/File:Flag_of_Montana.svg) | Public domain |
| `us-ne` | [Flag of Nebraska.svg](https://commons.wikimedia.org/wiki/File:Flag_of_Nebraska.svg) | Public domain |
| `us-nv` | [Flag of Nevada.svg](https://commons.wikimedia.org/wiki/File:Flag_of_Nevada.svg) | Public domain |
| `us-nh` | [Flag of New Hampshire.svg](https://commons.wikimedia.org/wiki/File:Flag_of_New_Hampshire.svg) | Public domain |
| `us-nj` | [Flag of New Jersey.svg](https://commons.wikimedia.org/wiki/File:Flag_of_New_Jersey.svg) | Public domain |
| `us-nm` | [Flag of New Mexico.svg](https://commons.wikimedia.org/wiki/File:Flag_of_New_Mexico.svg) | Public domain |
| `us-ny` | [Flag of New York (state).svg](https://commons.wikimedia.org/wiki/File:Flag_of_New_York_(state).svg) | Public domain |
| `us-nc` | [Flag of North Carolina.svg](https://commons.wikimedia.org/wiki/File:Flag_of_North_Carolina.svg) | Public domain |
| `us-nd` | [Flag of North Dakota.svg](https://commons.wikimedia.org/wiki/File:Flag_of_North_Dakota.svg) | Public domain |
| `us-oh` | [Flag of Ohio.svg](https://commons.wikimedia.org/wiki/File:Flag_of_Ohio.svg) | Public domain |
| `us-ok` | [Flag of Oklahoma.svg](https://commons.wikimedia.org/wiki/File:Flag_of_Oklahoma.svg) | Public domain |
| `us-or` | [Flag of Oregon.svg](https://commons.wikimedia.org/wiki/File:Flag_of_Oregon.svg) | Public domain |
| `us-pa` | [Flag of Pennsylvania.svg](https://commons.wikimedia.org/wiki/File:Flag_of_Pennsylvania.svg) | Public domain |
| `us-ri` | [Flag of Rhode Island.svg](https://commons.wikimedia.org/wiki/File:Flag_of_Rhode_Island.svg) | Public domain |
| `us-sc` | [Flag of South Carolina.svg](https://commons.wikimedia.org/wiki/File:Flag_of_South_Carolina.svg) | Public domain |
| `us-sd` | [Flag of South Dakota.svg](https://commons.wikimedia.org/wiki/File:Flag_of_South_Dakota.svg) | Public domain |
| `us-tn` | [Flag of Tennessee.svg](https://commons.wikimedia.org/wiki/File:Flag_of_Tennessee.svg) | Public domain |
| `us-tx` | [Flag of Texas.svg](https://commons.wikimedia.org/wiki/File:Flag_of_Texas.svg) | Public domain |
| `us-ut` | [Flag of Utah.svg](https://commons.wikimedia.org/wiki/File:Flag_of_Utah.svg) | Public domain |
| `us-vt` | [Flag of Vermont.svg](https://commons.wikimedia.org/wiki/File:Flag_of_Vermont.svg) | Public domain |
| `us-va` | [Flag of Virginia.svg](https://commons.wikimedia.org/wiki/File:Flag_of_Virginia.svg) | Public domain |
| `us-wa` | [Flag of Washington.svg](https://commons.wikimedia.org/wiki/File:Flag_of_Washington.svg) | Public domain |
| `us-wv` | [Flag of West Virginia.svg](https://commons.wikimedia.org/wiki/File:Flag_of_West_Virginia.svg) | Public domain |
| `us-wi` | [Flag of Wisconsin.svg](https://commons.wikimedia.org/wiki/File:Flag_of_Wisconsin.svg) | Public domain |
| `us-wy` | [Flag of Wyoming.svg](https://commons.wikimedia.org/wiki/File:Flag_of_Wyoming.svg) | Public domain |
