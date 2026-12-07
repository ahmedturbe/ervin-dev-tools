#!/usr/bin/env python3
"""Starts Ervin Dev Tools from this folder, whatever the current directory: `python3 ervin-dev-tools.py [folder]`."""

import os
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

from ervin_dev_tools.main import main  # noqa: E402

sys.exit(main())
