# tty1

The launcher of usr.games, an arcade in your terminal: one command that brings the games home, keeps them current, and starts them.

```sh
tty1                    # the floor: walk the games and play them
tty1 ls                 # the games, what you have, and what is newer
tty1 rustwake           # start a game, bringing it home first if need be
tty1 install rustwake   # bring a game home without starting it
tty1 update             # bring everything up to date, tty1 included
tty1 doctor             # say what this terminal can do
tty1 man rustwake       # a game's manual page, or tty1's own with no name
tty1 uninstall          # remove tty1 and its games from this computer
tty1 help               # the commands to start with
tty1 help all           # every command
```

`tty1` alone, in a terminal, opens the floor: a wall of the games to walk with the arrows or `h` `j` `k` `l`, the one you face in its own colours and its picture. Enter plays it, bringing it home or up to date first, and the floor comes back when the game ends. `+` and `-` choose one to three columns, `?` shows the keys, and `q` quits. Signed in, the wall also shows today's best, yours and your stamps. `F` marks the game you face as a favourite, with a `*` by its name, or unmarks it; favourites come first, A to Z, the next time the floor opens. `Tab` and `Shift+Tab` step the floor's pages, and `1` to `6` go to one: Games, the wall; Today, your day on one sheet; Boards, today's best of each game beside its picture; Card, this week's card; Prizes, the counter; and You, your profile, your plan, the sound and signing out. `Esc` goes back a step, and then to Games. A guest signs in on You, or with `S` from any page, as `tty1 login` signs in. The title and the floor make their sounds. `M` turns them off, or on again, from any page, as the Sound row on the You page does; in a field it is typed. Over SSH, and on Linux with no sound server, there are none. Off a terminal, `tty1` alone prints its help.

`tty1 run rustwake` does the same as `tty1 rustwake`. A command's own name, such as `ls`, is always the command and never a game's.

A game with no release yet is listed as having none.

Some games come in one program with others. Each has its own row in `tty1 ls` and starts by its name: `tty1 putt` brings home the program that holds it, opened at putt, and keeps beside it which of its games have rows, so that each starts with no network after. Signed in, a row also shows today's best, yours, and your stamps.

## Install

**In one line.** The installer checks the studio's signature on tty1's newest release before it keeps anything, and puts `tty1` in `~/.local/bin`:

```sh
curl -fsSL https://usr.games/install.sh | sh
```

On Windows, in PowerShell:

```powershell
irm https://usr.games/install.ps1 | iex
```

**With Go:** `go install usr.games/tty1@latest`.

**From a release.** Take the archive for your system from [the latest release](https://github.com/usrgames/tty1/releases/latest), with `manifest.json` and `manifest.json.sig`, and check them as [KEYS.md](https://github.com/usrgames/usr.games/blob/main/KEYS.md#check-a-release-by-hand) says. Then unpack it and put `tty1` where your shell finds it:

```sh
tar -xzf tty1_darwin_arm64.tar.gz
mv tty1 ~/.local/bin/
```

The archive holds `tty1`, its `LICENSE`, its manual page, `tty1.1`, and `NOTICES`, the licences of Go and of the modules `tty1` is built from.

**From the source.** `go build` in a clone of this repository.

## What it does, and what it will not do

- **Nothing is unpacked before it is checked.** A release's manifest has to carry the studio's signature. The archive is downloaded to its end and held to the size and the SHA-256 the manifest gives. Only then is it unpacked.
- **An archive is unpacked strictly.** Plain files with plain names, and nothing else: a path, a link, a device, or more than a release can hold stops it.
- **A game is put in place whole.** It is unpacked beside where it will live and moved in with one step. If anything fails, the game that was there is as it was.
- **It does not go back.** A "newest" release that is older than the one installed is refused, since that is what a release put back by someone else looks like. So is one older than the release the site's list of games names, on a first install as on an update. If the list cannot be read, the install goes ahead and says it could not check.
- **A game is brought home only if the list names it.** `tty1 rustwake` and `tty1 run rustwake` bring a game that is not installed home before they start it, and only a game the site's list of games names: a word the list does not name downloads nothing, and with no list nothing new is brought home.
- **The list of games is not trusted.** It says what to offer, and how old a release may be at least. Whatever it says, `tty1` installs only what the studio signed under that exact name. A row of the list leads only to a program the list also gives; one that names another is left out, and `tty1 ls` says which.
- **`tty1` replaces itself only if a release built it.** Built with `go install`, it says to update the same way. It runs the new `tty1` once, asking its version, before it moves it in, and if the new one does not run on this machine, the old one stays as it was.

## Signing in

From v0.4.0, `tty1` signs you in to the arcade, for what playing together will need: your handle in a room, and who is around.

```sh
tty1 login            # your email, then the code of six digits mailed to it
tty1 whoami           # the handle you are signed in as
tty1 logout           # sign out, here and at the arcade
tty1 account delete   # delete your account at once, once you type your handle
```

The first time, `tty1 login` also asks for a handle: 3 to 16 lowercase letters and digits. Other players see the handle, never the email, and `tty1` does not keep the email.

The session is kept in `session.json` in `tty1`'s folder, written so that only you can read it. `tty1` refuses one that is not yours, or whose mode lets others read it, in every command but `tty1 logout` and `tty1 uninstall`, which end its session and remove it all the same. On Windows the session is as private as the folder it is in. A session ends at `tty1 logout`, with the account, or after 180 days unused.

Signed in, `tty1 who` lists the players in the arcade now and their games, and `tty1 who --hide` keeps you off it (`--show` puts you back). `tty1 profile HANDLE` shows a player's profile: since when, the games played with their matches and wins, and their plan, the one line `tty1 plan "..."` sets. `tty1 profile` alone shows your own, with your tickets, which no one else sees. `tty1 scores breakshot` shows today's board, the ten best and your place. A player's mark, if they use one, is beside their handle in all three, and their title under it on their profile. Only signed-in players see any of it.

`tty1 card` shows this week's card, the same for everyone: its boxes, each a game and one of its stamps, which of them your runs have punched, and how many. A new card comes each Monday, UTC. `tty1 card --off` turns it off for you, so your runs punch no boxes and the card earns you nothing; `tty1 card --on` turns it on again, from your next run.

A game never gets the session. Signed in, starting a game asks the arcade for a token for playing, for 5 seconds at most, and gives the game `TTY1_PLAY` and `TTY1_RELAY`. The token opens the arcade's lobby, posts your runs and reads the day's board as you, and does nothing else: it cannot spend your tickets or change your account. It ends after 12 hours or when you sign out. Without one, the game plays as a guest, and a line says why.

## The prize counter

Signed in, `tty1` reaches the arcade's prize counter, where your tickets are traded for prizes; usr.games/arcade says which games earn them. A prize is a look and nothing more: a mark beside your handle, a title on your profile, or a felt or a cue for a game's table. Nothing at the counter changes a score.

```sh
tty1 prizes             # your tickets, every prize and its price, and which are yours
tty1 redeem felt blue   # trade tickets for a prize, once you type yes
tty1 use felt blue      # use it; tty1 use felt green goes back to the default
```

`tty1 redeem` says what a prize costs and what you have, and waits for the word `yes`: a prize cannot be traded back. A name of two words is one prize, so `tty1 use title night owl` and `tty1 use title night-owl` are the same.

Only `tty1` can redeem: it holds the session, and a game is never given it. What a game is given, beside its token for playing, is `TTY1_USES`, what you use of each kind, as `cue=maple,felt=blue,mark=none,title=none`. A game draws what it knows of them.

`tty1` prints a mark only if it is one symbol from a short list of old terminal symbols, and a title only if it is lowercase words, whatever the arcade sends. A prize or a mark it does not know is left out, never an error, so the counter can grow without a new `tty1`.

## doctor

`tty1 doctor` looks at the terminal it is running in and says what it found: whether it tells a game when a key is let go, whether it shows 24-bit colour, and how big it is, with what to change where something can be. It asks the terminal the question a game asks as it starts, draws nothing, and is done in a quarter second at most. A key pressed in that moment is lost.

It fails only where a game could not run at all: where its input or its output is not a terminal. A terminal that plays the games less well is told so, and that is no failure.

It says what the page `/terminals` of usr.games says, in the page's words. A test holds every sentence it borrows to that page.

## Where things are

| What | Where |
|---|---|
| Installed games | `~/.local/share/tty1/games/NAME/`, or under `$XDG_DATA_HOME`. Each holds what the archive held and the manifest that vouched for it; a program of several games also holds `rows.json`, which of them have rows. No game is put on your `PATH`. `tty1 uninstall` removes this folder, `tty1` itself and the line the installer added. On Windows it takes its folder off your `PATH` instead, and leaves its own file for you to delete. |
| The list of games | `https://usr.games/etc/games.json` |
| A game's releases | `https://github.com/usrgames/NAME.6/releases`: each game's own repository is private, and its releases are published from one beside it, named for its manual page |
| `tty1`'s own releases | `https://github.com/usrgames/tty1/releases` |
| What the floor keeps | `~/.local/share/tty1/floor.json`: the games started today, the games it has shown, which release each kept picture is of, whether its sounds are on or off, and the games marked as favourites; the pictures, from the site, in `pictures/` beside it |
| Your session, if you are signed in | `~/.local/share/tty1/session.json`: the relay, your handle, and the token that stands for you there, mode `0600` |
| Where you sign in | `https://relay.usr.games` |

On Windows, tty1 is at `%LOCALAPPDATA%\Programs\tty1\tty1.exe`, and what it keeps is under `%LOCALAPPDATA%\tty1`.

Four variables point it elsewhere, for trying it out: `TTY1_HOME` for the folder, `TTY1_SITE` for the site, `TTY1_RELEASES` for where the release repositories are, and `TTY1_RELAY` for where to sign in, https or http to this machine. None of them changes whose signature it accepts, and a session is used only at the relay it was made at.

## What is here

| Path | What |
|---|---|
| `main.go` | Wires the commands to this machine: its folders, its clock, the real network, its terminal. |
| `man/tty1.1` | The manual page. It is built into the program, and `tty1 man` shows it. A test holds it to the help. |
| `internal/cli` | The commands, and the order their steps go in. |
| `internal/floor` | The floor: the wall, its pages, its keys, and what it keeps. |
| `internal/words` | The sentences the commands and the floor both say. |
| `internal/fetch` | What is asked of the network: the site's list and its pictures, and a program's releases. |
| `internal/release` | Decides whether a release is the studio's: checks the signature of its manifest, then each file against the manifest. |
| `internal/release/allowed_signers` | The one key `tty1` trusts, the studio's root, built into the program. It is the list published at `usr.games/etc/allowed_signers`. |
| `internal/release/releasetest` | A studio with keys of its own, made for a test, so that other packages' tests can sign releases. |
| `internal/release/testdata` | A real release's manifest and signature, to test against. |
| `internal/shelf` | The folder of installed games. |
| `internal/unpack` | The strict unpacking of an archive. |
| `internal/version` | Comparing two release tags. |

## How a release is checked

A release holds `manifest.json`, which names every file with its size and SHA-256, and `manifest.json.sig`, a signature of the manifest in the form `ssh-keygen -Y sign` writes. The signature carries a certificate: the studio's root key vouches, for a year at a time, for the key that signs releases. [KEYS.md](https://github.com/usrgames/usr.games/blob/main/KEYS.md) in the site's repository tells the whole of it.

`tty1` accepts a manifest only if all of this holds:

- the signature is for a release, and for nothing else the key might sign;
- it was made with a certificate, and the built-in root signed that certificate;
- the certificate is for the studio's releases, has a serial no lower than this `tty1`'s, so that a renewal can retire a key, is in date by this machine's clock, and carries no condition `tty1` does not understand;
- the signature matches the manifest, to the byte;
- the manifest is the one asked for: this program, and a version no older than the one installed, nor than the one the list of games names.

Then a file is accepted only if the manifest names it, and it has the size and the SHA-256 the manifest gives.

## The check is written here

Reading SSH's signatures and certificates is done in this repository, with Go's standard library and nothing else. The cryptography itself, Ed25519 and SHA-2, is the standard library's.

That is a choice. No library outside this repository can change what `tty1` trusts, and the code reads only the one kind of key and of certificate the studio uses. The price is that this reading code is ours to get right, so the tests carry the weight:

- **Against the real `ssh-keygen`.** On keys made fresh for each run, the verdict of the machine's own `ssh-keygen` and of this code must be the same, case by case. Where this code is stricter on purpose, the test says so.
- **Against a real release**, signed with the studio's release key.
- **Every byte.** No copy of that real signature with one byte changed, dropped or added is accepted.
- **Fuzzing.** `make fuzz` throws made-up signatures at the reader: it must refuse them and never crash.
- **A stand-in for the network.** The commands are tested against a local server that plays the site and the releases, with releases signed inside the test. Every way an install has to stop is tried, and each time the game that was there must still run.

## Dependencies

`tty1` depends on [glonk](https://glonk.dev), the engine the games are built on, for the floor and for the question `doctor` asks the terminal, and on glonk's sound module, `glonk.dev/sound`, for the floor's sounds. Through that module, `tty1` for Linux needs glibc, as the games do. The packages that decide what is installed and run (`release`, `unpack`, `version`, `fetch` and `shelf`) import the standard library alone, and a test holds that.

## Working on it

```sh
make check
```

formats, tests and vets, for 64-bit and for 32-bit, since this code is all lengths and offsets, and vets for Windows. Where the machine has `mandoc`, it also holds the manual page to formatting without a warning.

```sh
make lint
```

runs staticcheck, at the version the studio pins; the first run needs the network to fetch it. CI runs it too, then holds the repository to the studio's standard, `STANDARD.md` in `usrgames/.github`.

A tag `v*` releases `tty1` through the workflow every usr.games repository shares: built, signed once a person has approved, tried on three kinds of machine, then published. [RELEASES.md](https://github.com/usrgames/.github/blob/main/RELEASES.md) says how, and how to rehearse it.

When the site's list of signers changes, `internal/release/allowed_signers` changes with it, and so does the fingerprint in the test that pins it. CI compares the file with the site's.

## License

MIT. See [LICENSE](LICENSE).
