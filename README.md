<img src="assets/avatar.jpg" alt="" width="72" align="right">

# Parcel for Pepper

Send a tracking number in a private chat. Parcel replies with an illustrated card that changes as the package moves. See the latest scan, mute a noisy shipment, or stop following it. The card stays in the same place in the conversation.

<p><img src="docs/desktop-375-transit.png" width="32%" alt="In transit with a Friday delivery estimate"> <img src="docs/desktop-375-delivery.png" width="32%" alt="Out for delivery, with Mute and Stop tracking buttons"> <img src="docs/desktop-375-delivered.png" width="32%" alt="Delivered"></p>

*One simulated shipment shown at three points in its journey, rendered by Pepper's desktop card component.*

## Try it

Send `1Z8A3V620349273456` to Parcel in a private chat. The card moves from In transit to Out for delivery and Delivered, about 15 seconds per step when idle. Send `1Z8A3V620349274321` to see a weather delay. Both fictional UPS-style numbers use fixed dates and stay local in every mode, even when live tracking is enabled. Parcel never sends them to EasyPost or UPS. Messaging still requires a connection to Pepper.

- **Mute** keeps the card up to date without alerts for that shipment. **Unmute** resumes them. Chat and device preferences still apply.
- **Stop tracking** ends one watch after confirmation. Send **/stop-all** to end all your active watches and pending requests immediately, even if a card has left the visible history.
- **Help** shows a short example for the configured mode.

While Parcel prepares a reply, Pepper can show a typing indicator in your private chat. Quick replies may arrive before you see it. Card taps and background checks stay silent.

## Setup

Use Pepper Node **1.1.17 or later** with clients that support direct cards. The worker checks for `ui.direct.v1` at startup. Run one worker per bot. Each assigned person gets a private chat shared across their own devices.

### With a coding agent

Give your agent this repository and this prompt.

> Install Parcel on my Pepper node in demo mode. Follow AGENTS.md. Use the latest stable tag, create an owner-only bot with the bundled avatar, and run it as a private service. Preserve existing registrations. Use my authorized private setup session or ask me for the missing access step without requesting secrets in chat. Verify its connection and show me how to try 1Z8A3V620349273456. Keep paid tracking off.

### By hand

Use macOS or Linux with Go 1.26+, current stable Rust and Cargo, a C compiler, Make and Python 3.10+. On macOS install the Xcode command line tools. On Linux install your distribution's C build tools and CA certificates.

1. Clone and build from a reviewed release.

   ```sh
   git clone --branch v1.0.3 https://github.com/friendlyventures/pepper-parcel.git
   cd pepper-parcel
   make check
   make build
   ```

2. Open **Manage node → Bots → New bot**. Name the bot **Parcel**, choose [the bundled portrait](assets/avatar.jpg) for the new bot, enable **Direct messages** and **Owner alerts**, and leave groups and additional assignments off. Keep the chat available. This bot needs direct messages to start a watch.
3. Run the setup helper in a private terminal. Supply the hosting node ID, bot ID and bot token from the deployment details. The token is hidden. Leave custom relays blank unless you operate your own.

   ```sh
   python3 scripts/worker.py configure
   python3 scripts/worker.py run
   ```

4. Check for `Parcel connected, mode=demo accounts=1`. Open Parcel in Pepper and send `1Z8A3V620349273456`. To run unattended, see [Operations](OPERATIONS.md).

To invite others, enable **Personal apps** and **Direct messages** and assign specific local contacts. Each person must message Parcel before a card can appear. Their watches, actions and alerts stay separate even when two people track the same number. Removing access discards that person's watches when the worker receives the new account list. Granting access again starts fresh.

## Real shipments

Parcel supports [EasyPost Trackers](https://docs.easypost.com/docs/trackers). The operator provides an eligible account and API key. Before enabling live mode, check [pricing](https://www.easypost.com/pricing/), [terms](https://legal.easypost.com/) and [carrier requirements](https://support.easypost.com/hc/en-us/articles/360044353091-Understanding-Trackers). Creating trackers can incur charges. Only track shipments you are authorized to follow.

| Mode | Configuration for a fresh installation | What to send |
| --- | --- | --- |
| Demo | `python3 scripts/worker.py configure` | `1Z8A3V620349273456` or `1Z8A3V620349274321` |
| Provider test | `python3 scripts/worker.py configure --mode test` | `USPS EZ3000000003` for one [canned status](https://docs.easypost.com/guides/tracking-guide) |
| Live | `python3 scripts/worker.py configure --mode live` | One number, optionally prefixed by the carrier |

For test or live mode, enter the matching provider key in the hidden prompt. Parcel requires an `EZTK` prefix for test and `EZAK` for live as an extra guard. Test mode only sends published USPS samples to EasyPost. Use a separate private state directory per mode. See [switching modes](OPERATIONS.md#switching-modes).

In live mode send a number on its own, or use `/track UPS <number>`. Parcel asks for confirmation before sending the number and optional carrier to EasyPost. The prompt expires after ten minutes. If automatic detection is ambiguous, try an explicit carrier such as USPS, UPS, FedEx or Canada Post. See [accepted input](internal/tracking/tracking.go) for supported prefixes. Some carriers require their own credentials.

Parcel checks active shipments about every 30 minutes. It alerts on status changes, significant scan details and new delivery estimates. Duplicate scans stay quiet. Errors back off. A failed delivery attempt can recover. Delivered, cancelled and terminal error statuses end the watch. Watches expire after 90 days. Each account can have 12 simultaneous watches or requests and attempt up to 20 provider registrations per rolling day. These limits do not cap your provider invoice.

## Privacy

The original number is part of your Pepper conversation and is visible to the bot operator. During tracking the worker keeps the number, provider ID, carrier and a minimal scan summary in a private, unencrypted directory. Cards mask the number and can show the scan city and region. A permitted notification preview can include the masked shipment and status. The operator should protect the host and its backups.

Stop ends local polling. It does not erase the original DM, existing Pepper history, backups or provider records. The worker never deletes a shared provider tracker. See [EasyPost retention](https://support.easypost.com/hc/en-us/articles/360042847591-Data-Retention).

## Development

`make check` runs tests and vet. `go test -race ./...` exercises offline fixtures, including provider HTTP stubs, grant rotation, restart and uncertain submission. No API key is needed. `make build` links the pinned Rust Iroh transport into the Go executable.

Released under [MIT](LICENSE). Setup and transport code draw on [Pepper RSS](https://github.com/friendlyventures/pepper-rss). Adapted relay code retains the [Pepper](https://github.com/friendlyventures/pepper) [Apache 2.0 license](LICENSE-APACHE) and [notice](NOTICE).
