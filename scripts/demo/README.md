# Recording the trial demo

`trial.py` plays a trial of a completely broken version. It takes 25 to 30 seconds
and needs no typing, so every recording looks the same.

You need Docker and Python 3.10 or newer. On Windows, run the script in WSL. Run all
commands in the root folder of the repository.

## 1. Start the stack

Do this before recording, as the first build can take a few minutes:

```bash
docker compose -f scripts/e2e/trials/compose.yml up -d --build
```

It is the stack of the end-to-end test. It uses its own ports, so the normal stack can
keep running.

## 2. Rehearse

```bash
python3 scripts/demo/trial.py --now
```

If it says that a backend is not healthy yet, wait a few seconds and try again.

## 3. Record

1. Make the terminal about 100 columns wide and 16 lines high, with a large font and a
   dark theme. The script needs 93 columns.
2. Start the script. It waits for you:

   ```bash
   python3 scripts/demo/trial.py
   ```

3. Put the recorder's frame around the terminal. On Windows,
   [ScreenToGif](https://www.screentogif.com) can record and edit GIFs. 10 frames per
   second are enough.
4. Start recording, click the terminal and press Enter.
5. Stop recording when the prompt is back.

You can run it as often as you like without restarting the stack.

## 4. Cut and save

Remove the frames before the first scene and after the last one. Save the result as
`docs/images/demo.gif`, if possible below 5 MB, and add it to the main README:

```markdown
![A broken version is stopped by the proxy](docs/images/demo.gif)
```

## 5. Clean up

```bash
docker compose -f scripts/e2e/trials/compose.yml down --volumes
```

## What happens on the screen

| Seconds | Scene |
| --- | --- |
| 0-4 | 300 users, all served by `app-v1` |
| 4-8 | The command that sends 20% of them to `app-broken` |
| 8-20 | The trial collects errors, but no user sees one |
| then 4 | The proxy stops the trial by itself |
| last 5 | Everyone is back on `app-v1` |

The numbers are real. `app-broken` passes health checks but drops every request, and
the proxy retries those on `app-v1`. It can do that only for safe requests without a
body, which is all this demo sends.

The middle part differs a little each time, because clients are picked at random and
the proxy needs 20 trial requests to judge. The times of the scenes are constants at the
top of the script.
