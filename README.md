<h1>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/seraph-wordmark-dark.svg">
    <img alt="Seraph" src="docs/images/seraph-wordmark.svg" height="64">
  </picture>
</h1>

Seraph is a WebDAV, CardDAV, CalDAV (and Subsonic) server with a distributed microservice architecture. It is written in Go (with a mobile app developed with Flutter/Dart, probably).

See the [architecture documentation](https://vortex375.github.io/seraph/c4/) (C4 diagrams) for how the services fit together.

This project is in very early development. It is mostly a fun side-project for me to learn more about distributed architectures.

The goal for this project is to become a self-hosted alternative to commercial cloud providers. Unlike software like [Nextcloud](https://nextcloud.com/), Seraph does not aim to be a collaboration platform. Instead, it is targeted at single-user or home / family use-cases.

# Goals

- support WebDAV, CardDAV, CalDAV and Subsonic protocols
- support access management using "spaces" - spaces group together resources (files, calendars etc.) and assign them to users and roles
- support indexing and searching for files (with optional full-text search capability)
- support media file previews (thumbnails)
- support sharing (generate links providing access to files)
- mobile app supporting:
  - access to files and sharing
  - automatic upload of photos
  - gallery mode which allows seamless browsing of local photos and those stored online
- support distributed microservice and "monolith" mode (all microservices running in one process)

Other things that would be cool:
- automatic image tagging and face recognition like [PhotoPrism](https://www.photoprism.app/)
- federated cloud features
- media stream transcoding
- file versioning / backup features

Things that probably won't be implemented:
- file synchronization (with the exception of photo upload) - there are great alternatives like [Syncthing](https://syncthing.net/) available
- collaborative editing / online editing of documents in general

# Music
Seraph exposes a [Subsonic](https://www.subsonic.org/pages/api.jsp) API alongside its other protocols.
The `music` service maintains the music library read model from user-owned Music Folders, mirroring the
`gallery` service, and the api-gateway serves the protocol. Third-party clients are configured with the
server URL `https://<host>/subsonic`; a method is reachable at `/subsonic/rest/<method>[.view]`, via GET
or POST, responding in XML or JSON according to the requested format (`f`).

# License
Seraph is licensed under the GNU Affero General Public License. See the [LICENSE](LICENSE) file for details.
