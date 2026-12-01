# Naming: from "SoundWaiver" to **Sourdine**

Checked 2026-11-24. Decision: **Sourdine**. Backups: **Hushkit** and **Tenu**.

## Why rename

* "Waiver" means a legal renunciation. It says "you give something up", which is the opposite of the promise.
* It sounds like "waver" (to hesitate, to tremble), and people will mix them up.
* "SoundWaiver" has three syllables and 11 letters. It is hard to say in French.

## Brief

* Short: two syllables at most, 8 letters at most.
* Easy to say in French and English.
* Evokes calm, a clear voice, silence or focus without being generic.
* Excluded from the start because taken or generic: Hush, Quiet, Mute, Silence, Clarity, and misspellings of "crisp" (Krisp).

## Method

Each name went through a script (kept outside the repo) and then manual web checks.

| Check | How | What it shows |
|---|---|---|
| Domains | RDAP. Verisign for `.com`, Google Registry for `.app`, Identity Digital for `.io`. HTTP 200 means registered, 404 means not registered. | The plain `whois` on this Mac stops at the IANA referral and reports false "free" results, so RDAP was used. Each endpoint was checked against a known name (google.io returns 200) and a made-up one (404). |
| Apple App Store | iTunes Search API, `entity=macSoftware` and `entity=software`, `limit=50`. Counts app titles that contain the name. | Clashes on the Mac App Store and the iOS App Store. |
| GitHub | `gh api search/repositories?q=NAME+in:name` gives a repo count. `gh api users/NAME` tells whether the handle is a user, an org or free. | How crowded the name is with developers. Whether the org handle is free. |
| Web | Web search for the name plus app, audio, software or company. | Existing audio, voice or meeting products. |
| Trademark | Web search for the name plus trademark, class 9, EUIPO, USPTO or INPI. | See the limits below. |

### Limits: read this before filing

**This is not a legal trademark clearance.** The official registers could not be queried from this environment:

* TMview/EUIPO rejected automated requests ("Request Rejected").
* WIPO Global Brand Database and INPI need an interactive browser, and none was available.
* The USPTO search is JavaScript-only.

So the trademark column covers only what web search shows (aggregators such as Justia and Markinton). Before any public launch, search these registers by hand in class 9 (software), and ideally classes 38 and 42 too:

* [EUIPO eSearch / TMview](https://www.tmdn.org/tmview/)
* [WIPO Global Brand Database](https://branddb.wipo.int/)
* [INPI base marques](https://data.inpi.fr/)
* [USPTO trademark search](https://tmsearch.uspto.gov/)

For a commercial launch, use a trademark attorney. Domain availability changes daily.

## Candidates and evidence

Columns: **Mac** and **iOS** give the number of App Store titles that contain the name, with examples. **GH repos** is the number of repositories with the name. **GH handle** says whether the GitHub user or org exists.

| Name | Idea | .com | .app | .io | Mac | iOS | GH repos | GH handle | Verdict |
|---|---|---|---|---|---|---|---|---|---|
| **Sourdine** | FR "sourdine" is an instrument's mute; "en sourdine" means muted, toned down. Also an English dictionary word (variant of *sordine*). | taken | taken | **free** | 0 | 0 | 5 | user (2 repos) | **Chosen** |
| Sordine | English/Italian form of the same word | taken | **free** | **free** | 0 | 0 | 1 | user | Rejected: too close to **SORDIN** (Sordin Värnamo AB, hearing protectors and headsets, US class 9 marks [3261825](https://markinton.com/trademark/sordin-78304888), [SORDIN SHARE](https://trademarks.justia.com/793/02/sordin-79302242.html)) |
| Sordino | Italian mute | taken | taken | taken | 0 | 0 | 12 | org | Rejected: [SORDINO US mark](https://trademark.justia.com/865/54/sordino-86554381.html); [Sordina](https://www.kvraudio.com/product/sordina-by-libre-wave) audio plugin |
| **Hushkit** | Aviation "hush kit": the part that quietens a jet engine | taken | taken | **free** | 0 | 0 | 3 | user (0 repos) | **Backup 1**. No product found ([search](https://www.google.com/search?q=%22Hushkit%22+app)). English-first. |
| **Tenu** | FR "tenu" (held, composed: "une voix tenue"); music *tenuto* | taken | taken | taken | 0 | 0 | 1300 | **free** | **Backup 2**. No app or company found. Weak meaning in English. |
| Tacet | Music: "be silent" | taken | taken | taken | 0 | 9, incl. "Decibel Meter dB Noise · Tacet" | 165 | org | Rejected: a noise app already uses it |
| Sotto | *sotto voce* | taken | taken | taken | 6 | 34 | 862 | user | Rejected: Mac dictation app "Sotto", "Sotto: Private Meeting Notes" ([everydev](https://www.everydev.ai/tools/sotto)) |
| Quell | to quell noise | taken | taken | taken | 1 "Quell: Deep Focus" | 23 | 915 | user | Rejected: [Quell: Deep Focus](https://apps.apple.com/app/id6775249705) is in the same focus/audio space |
| Stilla | Swedish "quiet" | taken | taken | taken | 0 | 9, incl. "Stilla: Meditation" | 398 | org | Rejected: crowded on iOS |
| Lull | lull | taken | taken | taken | 0 | 24, incl. "Lull - White Noise For Sleep" | 1745 | user | Rejected |
| Calmo | IT calm | taken | taken | taken | 0 | 1 | 454 | user | Generic |
| Serein | FR serene | taken | taken | taken | 1 "Serein: Floating Notes" | 5 | 871 | user | Rejected |
| Clair | FR clear | taken | taken | taken | 4 | 10 | 8693 | user | Generic |
| Plume | feather, light | taken | taken | taken | 5 | 12 | 3292 | user | Rejected: Plume Labs, Plume Home |
| Halo | | taken | taken | taken | 15 | 25 | 21998 | user | Generic |
| Sona | sound | taken | taken | taken | 1 "Sona – Binaural Beats" | 11 | 63925 | user | Rejected |
| Voxa | voice | taken | taken | taken | 2, incl. "Voxa: Meeting Transcription" | 25 | 2009 | org | Rejected: meeting app |
| Mezzo | *mezzo piano* | taken | taken | taken | 0 | 18 | 566 | org | Rejected |
| Ouate | FR cotton wool, muffled ("ouaté") | taken | taken | **free** | 0 | 2, incl. "Ouate — fall asleep, measured" | 15 | user | Rejected: sleep app; hard to say in English |
| Feutre | FR felt (damps sound) | taken | taken | **free** | 0 | 0 | 17 | user | Hard to say in English; also means "marker pen" |
| Baffle | acoustic baffle | taken | taken | taken | 1 | 3 | 229 | org | "baffled" means confused |
| Lumo | | taken | taken | taken | 9 | 29, incl. Lumo AI by Proton | 9121 | org | Rejected |
| Nuance | | taken | taken | taken | 0 | 14, incl. "Nuance Audio" | 940 | user | Rejected: Nuance (Microsoft) speech company |
| Murmur | | taken | taken | taken | 7 | 28 | 3190 | user | Rejected: speech-to-text apps |
| Murmure | FR murmur | taken | taken | **free** | 1 "Murmure AI" | | 143 | user | Rejected |
| Solace | | taken | taken | taken | 1 | 31 | 4243 | user | Generic |
| Aural | | taken | taken | taken | 4 | 24 | 3594 | org | Generic |
| Vela | | taken | taken | taken | 0 | 17 | 13639 | org | Crowded |
| Tacit | | taken | taken | taken | 0 | 17 | 1008 | user | Crowded |
| Velour | | taken | taken | taken | 1 | 12 | 1845 | org | No link to sound |
| Hushly | | taken | taken | taken | 0 | | 35 | user | Hushly is a B2B marketing SaaS |
| Muffle | | taken | taken | taken | 1 "Muffle: Mic Mute Button" | | 320 | user | Rejected: mic app |
| Still | | taken | taken | taken | | 33 | 12911 | user | Generic |
| Velum | | taken | taken | taken | | 2 | 380 | user | Medical word (soft palate) |
| Halcyon | calm | taken | taken | taken | 2 | 21 | 1914 | user | Three syllables, crowded |
| Lisse | FR smooth | taken | taken | taken | 0 | 3 | 556 | user | A Dutch town |
| Tacito / Tacita | | taken | taken | taken | 0 | | 63 / 70 | user | Weak |
| Stillo | | taken | taken | taken | 0 | | 179 | org | Weak |
| Hushel | | taken | taken | **free** | 0 | 1 | 5 | user | The "h" is silent in French: "uchel" |
| Hushr | | taken | taken | taken | 0 | | 66 | user | Dropped-vowel trope |
| Quieto | | taken | taken | taken | 0 | 2 "Quieto: Sleep & White Noise" | 95 | user | Rejected |
| Sereno | | taken | taken | taken | | | 749 | user | Generic |
| Voxen | | taken | taken | taken | | | 271 | user | Weak |
| Lullo | | taken | taken | taken | 0 | 3 baby-sleep apps | 40 | user | Rejected |
| Clarte | FR clarté | taken | taken | taken | | 2 | 111 | org | Accent lost |
| Douce | FR soft | taken | taken | taken | 0 | 5 | 623 | org | Weak |
| Calma | | taken | taken | taken | 2 | | 2396 | org | Too close to Calm |
| Velin / Ondine / Silvo | | taken | taken | taken | 0 | 0 to 5 | 188 to 498 | user | No meaning for the product |
| Mutea / Mutto | | taken | free / taken | **free** | | | 160 / 318 | user / org | Weak |
| Dehum | "de-hum" | taken | **free** | **free** | 0 | | 377 | user | Too technical |
| Feltro / Feltly | IT felt / felt-ly | taken | **free** | **free** | | | 49 / 2 | user / free | Feltly: [focus app](https://appgoblin.info/apps/6762401344) |
| Lento / Tenuto / Damper / Nette / Velvo / Sotta | | taken | | | | | | | Crowded or weak |

Blank cells mean the API returned an error or nothing was checked. Every `.com` of a real word is registered. That is expected and is why `.io` and `.app` matter.

## Shortlist

| | Sourdine | Hushkit | Tenu |
|---|---|---|---|
| Meaning | An instrument mute. It softens without silencing. "Mettre en sourdine" (to tone down) is exactly what the app does to the room. | A jet-engine silencer | Composed, held |
| French | Native, everyday word | "Hush" is unknown in French but easy to say | Native |
| English | Dictionary word (rare). Said "soor-DEEN", rhymes with *sardine*. | Obvious | Unclear |
| Length | 2 syllables, 8 letters | 2 syllables, 7 letters | 2 syllables, 4 letters |
| App Store clash | none (Mac and iOS) | none | none |
| Domain | `sourdine.io` free | `hushkit.io` free | none free |
| Web clash | only a [Jazzlab saxophone mute product](https://www.woodbrass.com/becs-saxophone-alto-jazzlab-sourdine-silencer-mk2-p185155.html) (class 15, musical instruments) | none found | none found |
| Trademark risk (not verified, see limits) | low to medium: no SOURDINE mark found by web search; SORDIN (class 9 hearing protection) is similar | unknown | unknown |

## Decision: **Sourdine**

* **It tells the story.** A *sourdine* is the mute a musician puts on a trumpet or a violin. The instrument still plays, only softer. The app does the same to your room, and your voice still comes through. The story gives the brand its visual language: the brass of the mute, the damped wave.
* **It is native for the owner** and dignified in English, where it is a real word used by musicians. It is not a made-up word or a misspelling.
* **No clash on the Mac App Store or the iOS App Store**, and no software or audio company found under the name.
* **`sourdine.io` is free.** Suggested bundle ID: `io.sourdine.app`.

Risks and next steps:

1. Register `sourdine.io` now. `sourdine.com` and `sourdine.app` are taken; `.com` belongs to a Korean registrar customer (whois hosting.kr).
2. Run the class 9 searches in EUIPO, INPI, WIPO and USPTO by hand, and look closely at **SORDIN** (Sordin Värnamo AB, class 9, hearing protection with Bluetooth). The goods are different and so are the spelling and the sound, but both are about sound and ears.
3. If the manual search finds a blocking mark, fall back to **Hushkit**: register `hushkit.io` and use `io.hushkit.app`.

## Sources

* Apple iTunes Search API: `https://itunes.apple.com/search?term=sourdine&entity=macSoftware` ([try it](https://itunes.apple.com/search?term=sourdine&entity=macSoftware&limit=50))
* RDAP: [sourdine.com](https://rdap.verisign.com/com/v1/domain/sourdine.com) (200), [sourdine.app](https://pubapi.registry.google/rdap/domain/sourdine.app) (200), [sourdine.io](https://rdap.identitydigital.services/rdap/domain/sourdine.io) (404, free)
* GitHub: [repos named sourdine](https://github.com/search?q=sourdine+in%3Aname&type=repositories)
* SORDIN marks: [Markinton 78304888](https://markinton.com/trademark/sordin-78304888), [Justia SORDIN SHARE](https://trademarks.justia.com/793/02/sordin-79302242.html), [Sordin SHARE app](https://apps.apple.com/app/id1553772283)
* Sotto: [everydev.ai](https://www.everydev.ai/tools/sotto), [Product Hunt](https://www.producthunt.com/products/sotto-5/makers)
* Quell: [App Store](https://apps.apple.com/app/id6775249705)
* Feltly: [AppGoblin](https://appgoblin.info/apps/6762401344)
* Krisp landscape (Aurio, Noise Blocker, Sanas): [Kaspersky overview](https://www.kaspersky.com/blog/noise-cancelling-software/39522/), [gitnux list](https://gitnux.org/best/microphone-noise-cancelling-software/)
