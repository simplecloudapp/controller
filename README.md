![SimpleCloud Controller][banner]

<div align="center">

[![License][badge-license]][license]
<br>

[![Discord][badge-discord]][social-discord]
[![Follow @simplecloudapp][badge-x]][social-x]
[![Follow @simplecloud.app][badge-bluesky]][social-bluesky]
[![YouTube][badge-youtube]][social-youtube]
<br>

</div>

The controller is the core of [SimpleCloud](https://simplecloud.app), a free tool to manage Minecraft networks. It keeps track of your network and decides which Minecraft servers should be running and where. The [serverhost](https://github.com/simplecloudapp/serverhost) then starts them on your machines.

## Features

- [x] **Server groups**: Always keeps as many servers running as you configured
- [x] **Scaling**: Starts new servers when more players join and stops them when they are no longer needed
- [x] **Multiple machines**: Finds a machine with enough free memory for every server
- [x] **Persistent servers**: Keeps single servers running that should never be deleted
- [x] **Rolling restarts**: Restarts a whole group without taking all of its servers down at once
- [x] **API**: Groups and servers can also be managed over HTTP

You can read more about how it works in our [documentation][docs-controller].

## Self-hosting

You can use our hosted version or run all of SimpleCloud on your own machines, including the dashboard. Both are free. The [self-hosting guide][docs-self-hosting] shows how to set it up with Docker Compose.

## License

This repository is licensed under the [GNU Affero General Public License v3.0][license].

[banner]: https://raw.githubusercontent.com/simplecloudapp/branding/refs/heads/main/readme/banner/controller.png
[license]: LICENSE
[docs-controller]: https://simplecloud.app/docs/en/manual/introduction/architecture/controller
[docs-self-hosting]: https://simplecloud.app/docs/en/manual/setup/self-hosting
[social-discord]: https://discord.simplecloud.app
[social-x]: https://x.com/simplecloudapp
[social-bluesky]: https://bsky.app/profile/simplecloud.app
[social-youtube]: https://www.youtube.com/@simplecloudapp
[badge-license]: https://img.shields.io/badge/agpl%203.0-blue.svg?style=flat-square&label=license&labelColor=18181b&color=e11d48
[badge-discord]: https://img.shields.io/badge/Community_Discord-d95652.svg?style=flat-square&logo=discord&color=27272a
[badge-x]: https://img.shields.io/badge/Follow_@simplecloudapp-d95652.svg?style=flat-square&logo=x&color=27272a
[badge-bluesky]: https://img.shields.io/badge/Follow_@simplecloud.app-d95652.svg?style=flat-square&logo=bluesky&color=27272a
[badge-youtube]: https://img.shields.io/badge/youtube-d95652.svg?style=flat-square&logo=youtube&color=27272a
