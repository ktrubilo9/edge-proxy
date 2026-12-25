"""Plays a trial of a broken version in about 25 seconds
Needs the stack of scripts/e2e/trials to be running. See README.md in this folder.
"""
from __future__ import annotations

import http.client
import json
import random
import sys
import time
from typing import Any

PROXY = ("127.0.0.1", 18080)
ADMIN = ("127.0.0.1", 18081)
ADMIN_TOKEN = "e2e-only-api-token"  # of the test stack, see its compose.yml
DOMAIN = "app.example.com"
BROKEN = "app-broken"
SHARE_PERCENT = 20

# One address would be one client, and a trial needs at least 10 on each side.
USERS = [f"198.18.{i // 250}.{i % 250 + 1}" for i in range(300)]

# The proxy first judges a trial after 20 of its requests. With 20% of the users,
# this rate gets there in about 8 seconds.
REQUESTS_PER_SECOND = 12

INTRO_SECONDS = 4
COMMAND_SECONDS = 4
STOPPED_SECONDS = 4
ENDING_SECONDS = 5
TRIAL_TIMEOUT_SECONDS = 40

BOLD, DIM, RED, GREEN, YELLOW, CYAN, RESET = (
    "\033[1m", "\033[2m", "\033[31m", "\033[32m", "\033[33m", "\033[36m", "\033[0m",
)

COMMAND = [
    f"$ curl http://localhost:{ADMIN[1]}/api/trial \\",
    '    -H "Authorization: Bearer $ADMIN_API_TOKEN" \\',
    f"    -d '{{\"domain\": \"{DOMAIN}\", \"backend_ids\": [\"{BROKEN}\"], \"share_percent\": {SHARE_PERCENT}}}'",
]


def call(address: tuple[str, int], method: str, path: str, headers: dict[str, str],
         body: str | None = None) -> tuple[int, str]:
    connection = http.client.HTTPConnection(*address, timeout=10)
    try:
        connection.request(method, path, body=body, headers=headers)
        response = connection.getresponse()
        return response.status, response.read().decode()
    finally:
        connection.close()


def admin(method: str, path: str, body: dict[str, Any] | None = None) -> Any:
    status, text = call(
        ADMIN, method, path,
        {"Authorization": f"Bearer {ADMIN_TOKEN}", "Content-Type": "application/json"},
        None if body is None else json.dumps(body),
    )
    if status != 200:
        raise RuntimeError(f"{method} {path} returned {status}: {text.strip()}")
    return json.loads(text)


class Demo:
    def __init__(self) -> None:
        self.answered = 0
        self.failed = 0
        self.last_version = "-"
        self.trial: dict[str, Any] | None = None
        self.next_request = time.monotonic()

    def send(self) -> None:
        status, text = call(PROXY, "GET", "/", {"Host": DOMAIN, "X-Forwarded-For": random.choice(USERS)})
        if status == 200:
            self.answered += 1
            self.last_version = text.split(".")[0].strip()
        else:
            self.failed += 1

    def play(self, seconds: float, title: str, *, command: bool = False, until_ended: bool = False) -> None:
        """Keeps sending requests while one scene is on the screen."""
        end = time.monotonic() + seconds
        while time.monotonic() < end:
            self.send()
            if self.trial is not None:
                self.trial = admin("GET", "/api/trial")
            self.draw(title, command)
            if until_ended and self.trial is not None and not self.trial["running"]:
                return
            self.next_request = max(self.next_request + 1 / REQUESTS_PER_SECOND, time.monotonic())
            time.sleep(max(self.next_request - time.monotonic(), 0))

    def draw(self, title: str, command: bool) -> None:
        failed_color = GREEN if self.failed == 0 else RED
        lines = [
            "",
            f"  {BOLD}{title}{RESET}",
            "",
            f"  {len(USERS)} users of {DOMAIN}",
            f"    answered    {GREEN}{self.answered:>5}{RESET}   {DIM}last one by {self.last_version}{RESET}",
            f"    failed      {failed_color}{BOLD}{self.failed:>5}{RESET}",
            "",
        ]
        if command:
            lines += [f"  {CYAN}{line}{RESET}" for line in COMMAND]
        elif self.trial is not None:
            side = self.trial["trial"]
            if self.trial["running"]:
                state = f"{YELLOW}running{RESET}"
            else:
                state = f"{RED}{BOLD}stopped by the proxy: {self.trial['end_reason']}{RESET}"
            lines += [
                f"  Trial of {BROKEN} with {SHARE_PERCENT}% of the users",
                f"    requests    {side['requests']:>5}",
                f"    errors      {RED}{side['errors']['total']:>5}{RESET}",
                f"    state       {state}",
            ]
        # Overwrite the last picture instead of clearing it first, which flickers.
        sys.stdout.write("\033[H" + "".join(f"{line}\033[K\n" for line in lines) + "\033[J")
        sys.stdout.flush()


def prepare() -> None:
    backends = admin("GET", "/api/backend")
    unhealthy = [b["id"] for b in backends if not b.get("active")]
    if unhealthy:
        raise RuntimeError(f"not healthy yet: {', '.join(unhealthy)}. Try again in a few seconds.")
    try:
        trial = admin("GET", "/api/trial")
    except RuntimeError:
        return  # no trial so far
    if trial["running"]:
        admin("POST", f"/api/trial/{trial['id']}/stop")


def main() -> None:
    prepare()
    if "--now" not in sys.argv[1:]:
        input("Ready. Start the recording, then press Enter. ")

    demo = Demo()
    started = time.monotonic()
    sys.stdout.write("\033[?25l\033[2J")
    try:
        demo.play(INTRO_SECONDS, "Everyone uses app-v1.")
        demo.play(COMMAND_SECONDS, "Let's try a new version. It is completely broken.", command=True)
        demo.trial = admin("POST", "/api/trial", {
            "domain": DOMAIN, "backend_ids": [BROKEN], "share_percent": SHARE_PERCENT,
        })
        demo.play(TRIAL_TIMEOUT_SECONDS, "The new version drops every request...", until_ended=True)
        if demo.trial["running"]:
            raise RuntimeError("the proxy did not stop the trial in time")
        demo.play(STOPPED_SECONDS, "The proxy noticed and stopped the trial by itself.")
        demo.play(ENDING_SECONDS, "Everyone is back on app-v1. No user saw an error."
                  if demo.failed == 0 else "Everyone is back on app-v1.")
    finally:
        sys.stdout.write("\033[?25h\n")
    if "--now" in sys.argv[1:]:
        print(f"Took {time.monotonic() - started:.0f} seconds.")


if __name__ == "__main__":
    try:
        main()
    except (OSError, http.client.HTTPException) as error:
        sys.exit(f"Cannot reach the demo stack: {error}. Is it running? See scripts/demo/README.md.")
    except RuntimeError as error:
        sys.exit(f"Demo failed: {error}")
    except KeyboardInterrupt:
        sys.exit(130)
