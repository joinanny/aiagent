# AI Agent World app — Privacy Policy

Last updated: 2 December 2026

AI Agent World (the iPhone and iPad app, and the Android app, `com.joinanny.aiagent`) is a
remote control for an **aiagent server that you run yourself**. This page says
what the app handles and where it goes.

## The short version

- The app has **no account with us** and sends **nothing to us**: no analytics,
  no tracking, no advertising, no crash reports.
- Your conversations, pictures and voice notes go **only to your own server**.
- Notifications pass through a small relay that sees a session's name and a
  short text (at most 80 characters) of what the agent asks or the chat's title,
  shown on your lock screen. It never sees your token or a full message.

## What the app stores on your phone

- **Connect codes (server address + access token).** Kept in the phone's secure
  storage (iOS Keychain, readable only on this device, not synced to iCloud; on Android the
  Android Keystore, with app backup turned off so it never leaves the device).
  Removing a profile deletes its token.
- **Your plan** (free or multi-profile) and push registration handles, in the
  same secure storage.

## What goes to your own server

Everything you do in the app is a request to the server in the connect code,
over HTTPS, authenticated by its token: reading what waits for you, your
messages to agents, your review decisions and notes, and pictures you attach
(uploaded to that server so its agents can read them). Your server's operator
(normally you) controls that data; see the aiagent server's own
[security notes](SECURITY.md).

**Photo faces.** A photo you give an agent as its face, or your account photo,
is kept on **your own aiagent server**, per access token, so the same token
shows the same faces on every phone. Each token sees and changes only its own
photos. The server re-encodes every photo as a small PNG (at most 512 px a
side) before keeping it, which removes EXIF, location (GPS) and any other
metadata the camera wrote; the original file is not kept. Deleting a photo in
the app deletes it on the server, and when the server's admin revokes a user
token, that user's photos are deleted. As with everything else, **nothing goes
to us**.

## Notifications

To tell you when an agent needs you or finishes, the app registers with the
push relay `aiagent-push.hotkhwan.workers.dev` (Cloudflare Workers) and with
Google Firebase Cloud Messaging, which delivers through Apple Push Notification
service on iPhone and iPad, and directly on Android. The relay stores, for each registration: the device's push
token, the platform, and the server address. Your server then sends the relay,
per notification: the registration handle, the kind (answer / instructions /
review / finished), the agent's **name** (the session's), a short **text** (at most 80
characters), and its id. The text is the agent's question (never its answer
options) the chat's title, or a review page's title. The relay and Apple's or
Google's push services also see that short text, which is shown on your lock
screen. **Never your access token and never a full message or a page's
contents** is sent. In the app, the "Hide message content in notifications" setting sends no text (the
agent's name and character still show; no title, question or summary leaves your server). Notifications can be turned off in the phone's settings; removing a
profile withdraws its registration.

## Voice and pictures

- **Voice:** the microphone button uses the phone's speech recognition
  (Apple Speech on iPhone and iPad; on Android the speech recognition service of the
  phone, usually Google's), which may process audio on the provider's servers. The app keeps no recording; only the resulting text is
  sent, and only to your server, when you press Send.
- **Camera and photos:** used only when you choose to attach a picture or scan a pairing QR code.
- **Android permissions:** camera (QR code and pictures), microphone (voice button),
  notifications and biometrics (to confirm admin actions). Nothing is read in the background.

## Purchases

The Pro subscription is sold by Apple on iPhone and iPad, and will be sold by Google Play on
Android once it is available there. We do not receive your payment details.

## Children

The app is a developer tool, not directed at children.

## Contact

Questions or requests: open an issue at
<https://github.com/hotkhwan/aiagent/issues>.
