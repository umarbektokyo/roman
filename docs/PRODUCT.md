# Roman: product map

What a person does here, page by page, and what each step stores about them.
The rule for every screen: one clear main action, honest state, no dead ends.

## Who it is for

- **Visitors**: curious people who saw Roman in the news. They want to see the
  pictures and, maybe, make one. They should get a real picture in under a minute,
  without an account.
- **Makers**: people who develop pictures, post them and follow others.
- **The operator** (admin): keeps the gallery clean and answers data requests.

## Site map

```mermaid
flowchart LR
  home["/ Home<br>(lander or feed)"] --> explore["/explore<br>sky map of real data"]
  home --> gallery["/top Gallery"]
  explore --> develop["/develop<br>editor"]
  gallery --> post["/p/:id picture"]
  post -->|Remix| develop
  post --> profile["/u/:handle profile"]
  develop -->|Post: needs an account| join["/join"]
  join --> codes["recovery codes<br>(shown once)"]
  codes --> develop
  develop -->|Posted| post
  home --> activity["/activity"]
  profile --> settings["/settings<br>account · privacy · data"]
  settings --> export["download my data"]
  settings --> delete["delete account<br>(7 days to undo)"]
  home --> about["/about · /privacy · /terms"]
  post -->|Report| admin["/admin reports"]
```

## Flows

### 1. First visit (no account)
1. **Home** shows a real Roman picture, one sentence on what this is, and
   **Start developing**. Below it is the gallery wall.
2. **Explore** shows where Roman has looked on the sky, as real footprints. Pick
   one (or join up to 4 neighbours).
3. **Develop** opens with a good default look. Guided controls first; Geek mode
   shows the maths.
4. **Download** works without an account (image only, or with the gold edge).
5. **Post** asks for an account in a sheet *over* the editor, so nothing is lost.

### 2. Join
- Handle (public), password (≥ 10 characters), and two unticked boxes: "I am
  16 or older" and "I accept the terms" (with the privacy notice linked).
- No email. Instead the account gets **8 recovery codes, shown once**, to
  download or copy. Each one resets the password once.
- Then straight back to where the person was.

### 3. Post, share, remix
- A post stores the *recipe* (dataset, region, parameters), and the server renders
  the image from it. The picture page shows the target, filters, credit, likes,
  comments and remixes.
- **Remix** opens the same recipe in the editor; the new post links back.
- An exported file with the gold edge carries the recipe too: dropping it on the
  editor opens it.

### 4. Social
- Like, comment, follow. The bell shows new likes, comments, remixes and follows.
- Home for logged-in people: **For you** (newest), **Following**, **Top**.

### 5. Your data (GDPR)
- **Settings → Your data → Download**: everything about you as one JSON file
  (account, profile, posts with recipes, comments, likes, follows, activity).
- **Settings → Delete account**: second click and your password. The account is
  hidden at once and removed for good after 7 days; logging in during those 7 days
  cancels it. Removal deletes the account, posts, images, comments, likes,
  follows and events that name it.
- Name, bio and handle can be changed at any time (rectification).

### 6. Reports and moderation (DSA notice and action)
- Every post and comment has **Report**, with a reason. Reports go to the admin
  queue at `/admin`, which can hide the content (the author sees why) or dismiss
  the report.

## What is stored, and why

| Data | Why | Legal basis | Kept |
|---|---|---|---|
| Handle, password hash (PBKDF2-SHA256, 600k) | log in | contract | until deletion |
| Name, bio (optional) | profile | contract | until deletion |
| Posts (recipe, rendered image), comments, likes, follows | the service | contract | until you delete them or the account |
| Activity events | the bell | contract | last 5000 site-wide |
| Recovery code hashes | account recovery | contract | until used or deletion |
| Session cookie `roman_s` (signed, HttpOnly) | stay logged in | strictly necessary | 90 days unused |
| IP address | rate limits against abuse | legitimate interest | memory only, ~1 hour, never written to disk |
| Reports (reporter, reason) | moderation | legal obligation (DSA) | 6 months after closing |

No analytics, no trackers, no third-party requests from the page, no email.
Fonts and all code are served by this site.

## What is not built (and why)

- Email notifications: would need an email address; the bell covers it.
- Direct messages: moderation cost is too high for a small site.
