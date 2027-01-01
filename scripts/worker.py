"""Private first-run setup for Pepper Parcel on macOS and Linux.

Adapted from friendlyventures/pepper-rss (MIT). Keeps the provider key in
its own file. Configuration is data, never a script run by your shell.
"""

import argparse
import getpass
import os
from pathlib import Path
import re
import stat
import warnings

HOME = Path.home() / ".pepper-parcel"
BINARY = Path(__file__).resolve().parents[1] / "parcel"
IDS = ("PEPPER_NODE_ID", "PEPPER_BOT_ID")
KEYS = (*IDS, "PEPPER_BOT_TOKEN", "PEPPER_RELAY_URLS", "PARCEL_MODE", "PARCEL_API_KEY_FILE")


def private(info, kind):
    if (not kind(info.st_mode) or info.st_uid != os.getuid()
            or info.st_mode & 0o077):
        raise SystemExit("Use your own private directory (0700) and regular files (0600).")


def validate(values):
    for name in IDS:
        if not re.fullmatch("[0-9a-f]{64}", values.get(name, "")):
            raise SystemExit("Expected 64 lowercase hexadecimal characters for " + name)
    if values[IDS[0]] == values[IDS[1]]:
        raise SystemExit("Node and bot IDs must be different.")
    if not re.fullmatch("[A-Za-z0-9_-]+", values.get("PEPPER_BOT_TOKEN", "")):
        raise SystemExit("Check the bot token in Manage node.")
    if "PEPPER_RELAY_URLS" in values:
        for relay in values["PEPPER_RELAY_URLS"].split(","):
            if not re.fullmatch(r"https://[A-Za-z0-9./:\[\]_-]+", relay):
                raise SystemExit("Expected comma-separated HTTPS relay URLs.")
    mode = values.get("PARCEL_MODE")
    if mode not in ("demo", "test", "live"):
        raise SystemExit("Expected demo, test or live mode.")
    expected = None if mode == "demo" else "provider.key"
    if values.get("PARCEL_API_KEY_FILE") != expected:
        raise SystemExit("Provide provider.key only when using test or live mode.")


def secret(label):
    with warnings.catch_warnings():
        warnings.simplefilter("error", getpass.GetPassWarning)
        try:
            return getpass.getpass(label).strip()
        except getpass.GetPassWarning:
            raise SystemExit("Use an interactive terminal with echo suppression.") from None


def configure(path, mode):
    if path.exists():
        raise SystemExit("Configuration already exists. Edit privately to rotate credentials.")
    print("Copy these values from Manage node > Bots > your bot.")
    values = {
        "PEPPER_NODE_ID": input("Node ID: ").strip(),
        "PEPPER_BOT_ID": input("Bot ID (Deployment details): ").strip(),
        "PEPPER_BOT_TOKEN": secret("Bot token (hidden): "),
        "PARCEL_MODE": mode,
    }
    relays = input("Custom relays (blank for default): ").strip()
    if relays:
        values["PEPPER_RELAY_URLS"] = relays
    if mode != "demo":
        values["PARCEL_API_KEY_FILE"] = "provider.key"
    validate(values)
    if mode != "demo":
        if mode == "live":
            print("Live tracking sends package information to EasyPost and can incur charges.")
        key = secret(f"EasyPost {mode} key (hidden): ")
        prefix = "EZTK" if mode == "test" else "EZAK"
        if not re.fullmatch(prefix + r"[^\s:]+", key):
            raise SystemExit("The provider key does not match the selected mode.")
        with (HOME / "provider.key").open("x", encoding="utf-8") as stream:
            stream.write(key + "\n")
    with path.open("x", encoding="utf-8") as stream:
        for name, value in values.items():
            stream.write(f"{name}={value}\n")
    print(f"Saved private configuration in {path}")


def load(path):
    values = {}
    fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
    with os.fdopen(fd, encoding="utf-8") as stream:
        private(os.fstat(fd), stat.S_ISREG)
        for line in stream:
            name, sep, value = line.rstrip("\n").partition("=")
            if not sep or name not in KEYS or name in values:
                raise SystemExit("Invalid or repeated worker setting.")
            values[name] = value
    validate(values)
    return values


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    actions = parser.add_subparsers(dest="action", required=True)
    setup = actions.add_parser("configure", help="Create a private configuration")
    setup.add_argument("--mode", choices=("demo", "test", "live"), default="demo")
    actions.add_parser("run", help="Start the configured Parcel worker")
    args = parser.parse_args()
    os.umask(0o077)
    if args.action == "configure":
        HOME.mkdir(mode=0o700, exist_ok=True)
    elif not HOME.is_dir():
        raise SystemExit("Run configure first.")
    private(HOME.lstat(), stat.S_ISDIR)
    path = HOME / "bot.env"
    if args.action == "configure":
        configure(path, args.mode)
        return
    if not BINARY.is_file():
        raise SystemExit("Run make build first.")
    if not path.exists():
        raise SystemExit("Missing bot.env. Run configure first.")
    env = {key: value for key, value in os.environ.items() if key not in KEYS}
    env.update(load(path))
    os.chdir(HOME)
    os.execve(BINARY, [str(BINARY)], env)


if __name__ == "__main__":
    try:
        main()
    except (OSError, UnicodeError, EOFError):
        raise SystemExit("Check your private terminal, configuration and file permissions.") from None
