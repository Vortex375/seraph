# Seraph

Seraph is a self-hosted WebDAV/CardDAV/CalDAV/Subsonic server for single-user,
family and home use. This file is the shared vocabulary — a glossary and
nothing else. Decisions live in [docs/adr/](docs/adr/).

## Language

### Storage and access

**File Provider**:
A service that exposes one filesystem — a local directory, an SMB share,
thumbnail storage — under a provider id. Files are addressed as a
`(providerId, path)` pair.
_Avoid_: backend, mount, storage adapter

**Space**:
A named grouping of file providers, mounted at chosen paths and assigned to
users. Spaces are the unit of access control; clients browse spaces, never raw
providers.
_Avoid_: share, volume, folder

**Share Link**:
A public link that makes one or more items (files or folders) available to
recipients without an account. A share of exactly one file opens that file
directly; every other share opens a folder of its items. Distinct from a
Space (which is access control) and from an SMB share (a file provider).
_Avoid_: share (alone), public folder, guest link

**Share Sheet**:
The modal bottom sheet opened from a Share button. It derives its actions
from the selected targets and the platform: Send, Share link (creates a
Share Link for the selected items) and Open with (one non-folder target).
_Avoid_: context menu, action sheet

**My Shares**:
The signed-in user's list of the Share Links they own, with edit and revoke
for each. Reachable from the app bar on every platform except share mode.
_Avoid_: shared links, my shares (lowercase is fine in prose)

**File Index**:
The searchable record of every known file, derived from file provider events.
_Avoid_: database, catalogue

**Thumbnail**:
A cached, downscaled rendering of a file at one of a fixed set of sizes.
_Avoid_: preview (that is the endpoint that serves them), miniature

**Music Folder**:
A folder in Seraph whose music files make up a user's library. Owned by one
user, identified by Space and path — the counterpart of a Gallery Source
Folder, but with no device side. Indexing a Music Folder is read-only:
Seraph never moves or deletes its files.
_Avoid_: library folder, source folder, playlist

**Track**:
One music file in a Music Folder, with its tags and file-format metadata.
_Avoid_: song, media item, file

**Subsonic API Key**:
A secret a user issues to one third-party client, named and revocable at any
time. Never used by the Seraph app itself.
_Avoid_: password, token, app password

### Player

**Recent playlist**:
One of the queues the app's player remembers across sessions: its track file
paths plus the track it was stopped at and the position within that track.
Exactly one recent playlist is *current*; the rest form a capped archive,
newest first. A device-local memory of past listening sessions — not to be
confused with a Subsonic Playlist, a named list of tracks the user curates on
the server through the Subsonic API.
_Avoid_: history entry, playback history, playlist (unqualified)

### Gallery Mode

**Gallery Mode**:
The app experience that presents photos held on the device and photos held in
Seraph as one continuous, chronologically ordered collection, hiding where each
one physically lives.
_Avoid_: photos view, album view

**Gallery Item**:
A single photo as the user perceives it, independent of how many copies exist.
One item may be backed by a copy on the device, a copy in Seraph, or both.
_Avoid_: photo, asset, media item, file

**Availability**:
Where a Gallery Item's copies currently are — exactly one of *Device only*,
*Synced*, or *Cloud only*.
_Avoid_: sync status, state, location

**Capture Date**:
When a photo was taken, as opposed to when its file was written or uploaded.
The ordering key of Gallery Mode, read from the photo itself; where the photo
does not say, Seraph falls back to the file's modification time, and failing
that, to when Seraph first saw it. Stored as a true instant plus, where the
photo allows it, the UTC offset at the place of capture, so every device
shows the time the clock showed where the photo was taken (ADR 0003).
_Avoid_: date taken, timestamp, modification time, upload date

**Place**:
The city, region and country a photo was taken in, resolved offline from its
coordinates against an embedded GeoNames/Natural Earth dataset — never a
raw coordinate, never an address, never looked up online.
_Avoid_: location, address, geotag

**Photo Query**:
What a user is looking for in their photos, in structured form: an optional
visual description, required people, an optional Place, an optional Capture Date
range and an optional content tag.
_Avoid_: search query, filter

**Sync Pair**:
A configured mapping from one Local Source on a device to one folder in Seraph.
Photos found in the source are uploaded to the matching location under the
Seraph folder, preserving their relative path. A Sync Pair belongs to the device
that holds its Local Source.
_Avoid_: backup rule, folder mapping, sync job

**Local Source**:
The device-side half of a Sync Pair: wherever photos come from on this device,
together with a relative path for each one. On Android that is a folder and the
paths beneath it; the term stays deliberately vague about *how* a device
organises photos, because not every platform has folders.
_Avoid_: camera folder, DCIM, local album

**Gallery Source Folder**:
A folder in Seraph whose photos appear in Gallery Mode. Every Sync Pair's Seraph
folder is one; further ones can be added on their own, for photos Seraph holds
but no device uploads. They belong to the user, not to a device. Its device-side
counterpart is a Local Folder.
_Avoid_: gallery folder, album, watched folder

**Local Folder**:
A folder on this device whose photos appear in Gallery Mode — the device-side
counterpart of a Gallery Source Folder, and unlike it, known only to the device
that holds it. Selecting Local Folders decides what the gallery displays and
what it counts as backed up; it never moves, uploads or deletes a file, and it
never changes what the device is scanned for.
_Avoid_: album, bucket, device album, camera roll, watched folder, local source

**Upload**:
The one-way transfer of a Gallery Item from device to Seraph. Seraph never
pushes photos back to the device automatically, and neither side's deletions
propagate to the other.
_Avoid_: sync, backup, transfer

**Verified**:
Seraph has independently confirmed that it holds a Gallery Item's photo.
Distinct from having finished uploading it: a Verified photo is one Seraph
reports back as present, not one the device believes it sent. Only Verified
photos may have their device copy removed.
_Avoid_: uploaded, backed up, confirmed

**Erase**:
An explicit, user-initiated action that removes both the Seraph copy and the
device copy of a Gallery Item. Distinct from deleting on one side, which never
affects the other.
_Avoid_: delete, purge, remove everywhere

### Chat agent

**Agent Link**:
Something the agent's answer points to (a file, folder, album, track or
playlist), created only from what the agent's tools returned and stored with
the answer so it keeps working.
_Avoid_: citation, source, URL

**Generated Image**:
A picture created by the image model at the user's request. Belongs to one answer in one
chat; knows the description it was made from, the Reference Photos used, and the earlier Generated Image it was
refined from, if any. Not a Gallery Item unless the user saves it into a Gallery Source Folder.
_Avoid_: generated photo, AI image, image (unqualified)

**Reference Photo**:
Any image the user confirmed as input for a Generated Image, chosen by the user or the agent. It need not
show a person or be a Gallery Item.
_Avoid_: reference image, input photo, source photo

**Source Image**:
An image the user chose to refine, from a viewer or the gallery selection. Its chat keeps sanitized copies of one or
several, numbered in the order they were picked ("picture 1"), the starting point of that chat's chain of Generated
Images; each may be a device-only photo. Not a Gallery Item and in no Space.
_Avoid_: original photo, input image

### Operations

**Job**:
One background process Seraph reports progress for, identified by a key —
either a *Queue Job* (an open-ended work queue, reporting its backlog) or a
*Batch Job* (a finite pass, reporting done out of total). Visible to space
admins only.
_Avoid_: task, process, activity
