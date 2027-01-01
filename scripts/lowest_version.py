#!/usr/bin/env python3
"""The lowest version a release may have. hyperclay.com stops every app below it in an account that has a .hyperclay
page (FIRST_WITH_NEW_ENDING in hyperclay-teams/packages/core/src/old-app.js).

Usage: scripts/lowest_version.py <version>   prints why and exits 1 when it is too low
"""

import sys

LOWEST = (2, 5, 0)


def check(version):
    if tuple(int(part) for part in version.split('.')) < LOWEST:
        lowest = '.'.join(map(str, LOWEST))
        raise ValueError(f'v{version} is below {lowest}. hyperclay.com stops syncing with every app below {lowest} once an account '
                         f'has a .hyperclay page, so this release would end sync for the people who install it. Release {lowest} or higher.')


if __name__ == '__main__':
    try:
        check(sys.argv[1])
    except ValueError as error:
        sys.exit(str(error))
