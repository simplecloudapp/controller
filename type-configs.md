# Server Configuration Files

## Group Config (lobby.yaml)
```yaml
---
name: lobby

type: SERVER
min-memory: 1024
max-memory: 2048
max-players: 50

tags:
  - lobby # silenthub would also get that, so that when we stop servers with the lobby tag all lobbies (including silenthub) will stop

properties:

deployment:
  strategy: whitelist  # whitelist or blacklist
  hosts:
    - name: main-host-1
      priority: 1
    - name: main-host-2
      priority: 2
  
  scaling:
    min-servers: 0
    max-servers: 3
    scaling-mode: SLOTS # SERVER
    available-slots: 10
    player-threshold: 0.8  # scale up when 80% of total capacity is reached

    scale-down:
      idle-time: 3m         # scale down after 5 minutes of low usage
      ignore-players: true

workflows:
  when:
    start:
      - # volume wird automatisch gesetzt, wenn in blueprint
    stop:
      - lifecycle/delete

  manual:
    - default/backup
    - default/copy-to-template

source:
  type: blueprint
  blueprint: "<blueprint-id>"
  # OR: type: image
  # OR: image: "ghcr.io/user/custom-image:latest"
  # Aber wie machen wir static hier ???
```

## Persistent Server Config (persistent-server.yaml)
```yaml
---
name: persistent-server

type: SERVER
min-memory: 1024
max-memory: 2048
max-players: 50

tags:
  - persistent
  - lobby

properties:

deployment:
  host: main-host-1  # specific host as required for persistent servers

workflows:
  when:
    start:
      - # volume wird automatisch gesetzt, wenn in blueprint
    stop:
      - lifecycle/delete

  manual:
    - default/backup
    - default/copy-to-template

source:
  type: blueprint
  blueprint: "<blueprint-id>"
  # OR: type: image
  # OR: image: "ghcr.io/user/custom-image:latest"
  # Aber wie machen wir static hier ???
```

## Blueprint Config (citybuild.yaml)
```yaml
# Lobby Server Blueprint

configurator: paper_velocity
minecraft-version: 1.21.4 # für modrinth
server-url: https://api.papermc.io/v2/projects/paper/versions/1.21.4/builds/71/downloads/paper-1.21.4-71.jar
server-software: Paper # für modrinth , display
software-version: 1.21.4

runtime:
  type: "java" # (java, binary) replace "type" java version is infered
  with:
    version: "21" # nimmt standardmäßig wert aus simplecloud config aber kann auch angegeben werden vom user
    options: ["-XX", "-XmX"]
    args: ["test", "123"]

workflow: # zum erstellen
  - lifecycle/setup
  - sc-plugins/copy-droplet-plugins
  - sc-plugins/download-npcs
  - sc-plugins/download-placeholder
  - sc-plugins/download-prefixes
  - sc-plugins/download-signs 
```