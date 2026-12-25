import { faker } from '@faker-js/faker';
import * as fs from 'fs';
import * as crypto from 'crypto';

// Helper function to generate UUID v4
const generateUUID = (): string => {
    return crypto.randomUUID();
};

// Helper function to escape SQL strings
const escapeSql = (str: string | null): string => {
    if (str === null) return 'NULL';
    return `'${str.replace(/'/g, "''")}'`;
};

// Helper function to format arrays for PostgreSQL
const formatArray = (arr: string[]): string => {
    if (arr.length === 0) return "'{}'";
    return `'{${arr.map(item => `"${item.replace(/"/g, '\\"')}"`).join(',')}}'`;
};

// Helper function to format JSON for PostgreSQL
const formatJson = (obj: any): string => {
    return escapeSql(JSON.stringify(obj));
};

// Configuration
const config = {
    controllers: 0,
    mcNetworks: 1000,
    passwordsPerNetwork: 3,
    serverhostsPerNetwork: 1,
    blueprintsPerNetwork: 10,
    serverGroupsPerNetwork: 150,
    persistentServersPerNetwork: 0,
    serversPerGroup: 0,
    serversPerPersistent: 0,
};

// Data storage
const controllerIds: string[] = ["test"];
const mcNetworkIds: string[] = [];
const serverhostIds: Map<string, string[]> = new Map();
const blueprintIds: Map<string, string[]> = new Map();
const serverGroupIds: Map<string, string[]> = new Map();
const persistentServerIds: Map<string, string[]> = new Map();

// Generate data
let sql = `-- Generated test data
-- Generated at: ${new Date().toISOString()}

`;

// Generate Controllers
sql += '-- Controllers\n';
for (let i = 0; i < config.controllers; i++) {
    const id = `controller-${faker.string.alphanumeric(12)}`;
    controllerIds.push(id);
    const createdAt = faker.date.past({ years: 2 });
    const updatedAt = faker.date.between({ from: createdAt, to: new Date() });

    sql += `INSERT INTO controllers (id, created_at, updated_at) VALUES (${escapeSql(id)}, '${createdAt.toISOString()}', '${updatedAt.toISOString()}');\n`;
}
sql += '\n';

// Generate MC Networks
sql += '-- MC Networks\n';
for (let i = 0; i < config.mcNetworks; i++) {
    const id = generateUUID();
    mcNetworkIds.push(id);
    const name = `${faker.company.name()} Network`;

    // Only use controller IDs that actually exist in the controllers table
    // Use a fixed set of controller IDs from our array, with 80% probability of assigning one
    let assignedController = null;
    if (controllerIds.length > 0 && Math.random() < 0.8) {
        // Ensure we're selecting from our actual list of controller IDs
        const randomIndex = Math.floor(Math.random() * controllerIds.length);
        assignedController = controllerIds[randomIndex];
    }

    const createdAt = faker.date.past({ years: 2 });
    const updatedAt = faker.date.between({ from: createdAt, to: new Date() });

    sql += `INSERT INTO mc_networks (id, name, assigned_controller_id, created_at, updated_at) VALUES ('${id}', ${escapeSql(name)}, ${assignedController ? escapeSql(assignedController) : 'NULL'}, '${createdAt.toISOString()}', '${updatedAt.toISOString()}');\n`;
}
sql += '\n';

// Generate MC Network Passwords
sql += '-- MC Network Passwords\n';
// Make sure we only use network IDs that actually exist in the mc_networks table
const validNetworkIds = [...mcNetworkIds]; // Create a copy to avoid modifying the original array
for (const networkId of validNetworkIds) {
    for (let i = 0; i < config.passwordsPerNetwork; i++) {
        const id = generateUUID();
        const passwordHash = faker.string.hexadecimal({ length: 64 });
        const name = faker.helpers.maybe(() => `${faker.word.adjective()}_password`, { probability: 0.7 });
        const createdAt = faker.date.past({ years: 1 });
        const updatedAt = faker.date.between({ from: createdAt, to: new Date() });

        sql += `INSERT INTO mc_network_passwords (id, mc_network_id, password_hash, name, created_at, updated_at) VALUES ('${id}', '${networkId}', ${escapeSql(passwordHash)}, ${name ? escapeSql(name) : 'NULL'}, '${createdAt.toISOString()}', '${updatedAt.toISOString()}');\n`;
    }
}
sql += '\n';

// Generate Serverhosts
sql += '-- Serverhosts\n';
for (const networkId of mcNetworkIds) {
    const hosts: string[] = [];
    for (let i = 0; i < config.serverhostsPerNetwork; i++) {
        const id = generateUUID();
        hosts.push(id);
        const hostName = `${faker.helpers.arrayElement(['node', 'server', 'host', 'machine'])}-${faker.string.alphanumeric(6)}.${faker.internet.domainName()}`;
        const maximumMemory = faker.helpers.arrayElement([8192, 16384, 32768, 65536, 131072]);
        const lastKeepAlive = faker.date.recent({ days: 1 });
        const createdAt = faker.date.past({ years: 1 });
        const updatedAt = faker.date.between({ from: createdAt, to: new Date() });

        sql += `INSERT INTO serverhosts (id, mc_network_id, host_name, maximum_memory, last_keep_alive, created_at, updated_at) VALUES ('${id}', '${networkId}', ${escapeSql(hostName)}, ${maximumMemory}, '${lastKeepAlive.toISOString()}', '${createdAt.toISOString()}', '${updatedAt.toISOString()}');\n`;
    }
    serverhostIds.set(networkId, hosts);
}
sql += '\n';

// Generate Blueprints
sql += '-- Blueprints\n';
for (const networkId of mcNetworkIds) {
    const blueprints: string[] = [];
    for (let i = 0; i < config.blueprintsPerNetwork; i++) {
        const id = generateUUID();
        blueprints.push(id);
        const name = `${faker.helpers.arrayElement(['survival', 'creative', 'minigames', 'lobby', 'skyblock', 'factions'])}_blueprint_${i + 1}`;
        const configurator = faker.helpers.arrayElement(['vanilla', 'bukkit', 'spigot', 'paper', 'forge', 'fabric']);
        const minecraftVersion = faker.helpers.arrayElement(['1.20.4', '1.20.1', '1.19.4', '1.19.2', '1.18.2', '1.17.1']);
        const serverUrl = faker.internet.url();
        const serverSoftware = faker.helpers.arrayElement(['paper', 'spigot', 'bukkit', 'vanilla', 'forge', 'fabric']);
        const softwareVersion = faker.system.semver();
        const runtimeConfig = {
            jvmArgs: faker.helpers.arrayElements(['-Xms2G', '-Xmx4G', '-XX:+UseG1GC', '-XX:MaxGCPauseMillis=50'], { min: 2, max: 4 }),
            autoRestart: faker.datatype.boolean(),
            maxPlayers: faker.number.int({ min: 10, max: 200 })
        };
        const workflowSteps = faker.helpers.arrayElements(['download', 'extract', 'configure', 'install_plugins', 'setup_world', 'optimize'], { min: 3, max: 6 });
        const createdAt = faker.date.past({ years: 1 });
        const updatedAt = faker.date.between({ from: createdAt, to: new Date() });

        sql += `INSERT INTO blueprints (id, mc_network_id, name, configurator, minecraft_version, server_url, server_software, software_version, runtime_config, workflow_steps, created_at, updated_at) VALUES ('${id}', '${networkId}', ${escapeSql(name)}, ${escapeSql(configurator)}, ${escapeSql(minecraftVersion)}, ${escapeSql(serverUrl)}, ${escapeSql(serverSoftware)}, ${escapeSql(softwareVersion)}, ${formatJson(runtimeConfig)}, ${formatArray(workflowSteps)}, '${createdAt.toISOString()}', '${updatedAt.toISOString()}');\n`;
    }
    blueprintIds.set(networkId, blueprints);
}
sql += '\n';

// Generate Server Groups
sql += '-- Server Groups\n';
for (const networkId of mcNetworkIds) {
    const groups: string[] = [];
    const blueprints = blueprintIds.get(networkId) || [];

    for (let i = 0; i < config.serverGroupsPerNetwork; i++) {
        const id = generateUUID();
        groups.push(id);
        const name = `${faker.helpers.arrayElement(['lobby', 'survival', 'creative', 'minigames', 'pvp', 'skyblock'])}_group_${i + 1}`;
        const type = faker.helpers.arrayElement(['LOBBY', 'GAME', 'PROXY', 'BUILD', 'MINIGAME']);
        const minMemory = faker.helpers.arrayElement([1024, 2048, 4096]);
        const maxMemory = minMemory * faker.number.int({ min: 2, max: 4 });
        const maxPlayers = faker.number.int({ min: 20, max: 200 });
        const tags = faker.helpers.arrayElements(['production', 'development', 'testing', 'premium', 'vip', 'public'], { min: 1, max: 3 });
        const properties = {
            region: faker.location.countryCode(),
            priority: faker.number.int({ min: 1, max: 10 }),
            enabled: faker.datatype.boolean()
        };
        const deploymentStrategy = faker.helpers.arrayElement(['blacklist']);
        const deploymentConfig = {
            weight: faker.number.int({ min: 1, max: 10 }),
            maxServers: faker.number.int({ min: 5, max: 50 })
        };

        const scalingConfig = {
            min_servers: faker.number.int({ min: 1, max: 5 }),
            max_servers: faker.number.int({ min: 10, max: 100 }),
            scaling_mode: faker.helpers.arrayElement(['SLOTS', 'SERVERS']),
            available_slots: 10,
            player_threshold: 0.8,
            scale_down: {
                idle_time: "3m",
                ignore_players: true
            }
        };
        const workflowsConfig = {
            onStart: ['init', 'load_plugins'],
            onStop: ['save_world', 'backup']
        };
        const sourceType = faker.helpers.arrayElement(['blueprint', 'image']);
        const blueprintId = sourceType === 'blueprint' && blueprints.length > 0 ? faker.helpers.arrayElement(blueprints) : null;
        const image = sourceType === 'image' ? `${faker.internet.domainName()}/minecraft:${faker.system.semver()}` : null;
        const createdAt = faker.date.past({ years: 1 });
        const updatedAt = faker.date.between({ from: createdAt, to: new Date() });

        sql += `INSERT INTO server_groups (id, mc_network_id, name, type, min_memory, max_memory, max_players, tags, properties, deployment_strategy, deployment_config, scaling_config, workflows_config, source_type, blueprint_id, image, created_at, updated_at) VALUES ('${id}', '${networkId}', ${escapeSql(name)}, ${escapeSql(type)}, ${minMemory}, ${maxMemory}, ${maxPlayers}, ${formatArray(tags)}, ${formatJson(properties)}, ${escapeSql(deploymentStrategy)}, ${formatJson(deploymentConfig)}, ${formatJson(scalingConfig)}, ${formatJson(workflowsConfig)}, ${escapeSql(sourceType)}, ${blueprintId ? `'${blueprintId}'` : 'NULL'}, ${image ? escapeSql(image) : 'NULL'}, '${createdAt.toISOString()}', '${updatedAt.toISOString()}');\n`;
    }
    serverGroupIds.set(networkId, groups);
}
sql += '\n';

// Generate Persistent Servers
sql += '-- Persistent Servers\n';
for (const networkId of mcNetworkIds) {
    const persistents: string[] = [];
    const blueprints = blueprintIds.get(networkId) || [];
    const hosts = serverhostIds.get(networkId) || [];

    for (let i = 0; i < config.persistentServersPerNetwork; i++) {
        const id = generateUUID();
        persistents.push(id);
        const name = `${faker.helpers.arrayElement(['main', 'hub', 'spawn', 'world'])}_persistent_${i + 1}`;
        const type = faker.helpers.arrayElement(['HUB', 'MAIN', 'SPAWN', 'WORLD', 'SPECIAL']);
        const minMemory = faker.helpers.arrayElement([2048, 4096, 8192]);
        const maxMemory = minMemory * faker.number.int({ min: 2, max: 4 });
        const maxPlayers = faker.number.int({ min: 50, max: 500 });
        const tags = faker.helpers.arrayElements(['persistent', 'always-on', 'critical', 'main', 'backup'], { min: 1, max: 3 });
        const properties = {
            autoSave: faker.datatype.boolean(),
            backupInterval: faker.number.int({ min: 300, max: 3600 }),
            world: faker.lorem.word()
        };
        const serverhostId = hosts.length > 0 ? faker.helpers.maybe(() => faker.helpers.arrayElement(hosts), { probability: 0.7 }) : null;
        const workflowsConfig = {
            onStart: ['restore_world', 'load_plugins'],
            onStop: ['save_world', 'create_backup']
        };
        const sourceType = faker.helpers.arrayElement(['blueprint', 'image']);
        const blueprintId = sourceType === 'blueprint' && blueprints.length > 0 ? faker.helpers.arrayElement(blueprints) : null;
        const image = sourceType === 'image' ? `${faker.internet.domainName()}/minecraft:${faker.system.semver()}` : null;
        const createdAt = faker.date.past({ years: 1 });
        const updatedAt = faker.date.between({ from: createdAt, to: new Date() });

        sql += `INSERT INTO persistent_servers (id, mc_network_id, name, type, min_memory, max_memory, max_players, tags, properties, serverhost_id, workflows_config, source_type, blueprint_id, image, created_at, updated_at) VALUES ('${id}', '${networkId}', ${escapeSql(name)}, ${escapeSql(type)}, ${minMemory}, ${maxMemory}, ${maxPlayers}, ${formatArray(tags)}, ${formatJson(properties)}, ${serverhostId ? `'${serverhostId}'` : 'NULL'}, ${formatJson(workflowsConfig)}, ${escapeSql(sourceType)}, ${blueprintId ? `'${blueprintId}'` : 'NULL'}, ${image ? escapeSql(image) : 'NULL'}, '${createdAt.toISOString()}', '${updatedAt.toISOString()}');\n`;
    }
    persistentServerIds.set(networkId, persistents);
}
sql += '\n';

// Generate Servers
sql += '-- Servers\n';
let serverCount = 0;

// Servers for server groups
for (const networkId of mcNetworkIds) {
    const groups = serverGroupIds.get(networkId) || [];
    const hosts = serverhostIds.get(networkId) || [];

    for (const groupId of groups) {
        const numericalIdMap = new Map<string, number>();

        for (let i = 0; i < config.serversPerGroup; i++) {
            const id = generateUUID();
            const serverhostId = hosts.length > 0 ? faker.helpers.maybe(() => faker.helpers.arrayElement(hosts), { probability: 0.9 }) : null;
            const numericalId = i + 1;
            const ip = faker.helpers.maybe(() => faker.internet.ipv4(), { probability: 0.8 });
            const port = faker.helpers.maybe(() => faker.number.int({ min: 25565, max: 35565 }), { probability: 0.8 });
            const minMemory = faker.helpers.arrayElement([512, 1024, 2048, 4096]);
            const maxMemory = minMemory * faker.number.int({ min: 2, max: 4 });
            const maxPlayers = faker.number.int({ min: 20, max: 100 });
            const playerCount = faker.number.int({ min: 0, max: maxPlayers });
            const properties = {
                gameMode: faker.helpers.arrayElement(['survival', 'creative', 'adventure', 'spectator']),
                difficulty: faker.helpers.arrayElement(['peaceful', 'easy', 'normal', 'hard']),
                pvp: faker.datatype.boolean()
            };
            const state = faker.helpers.arrayElement(['PREPARING', 'STARTING', 'RUNNING', 'STOPPING', 'STOPPED', 'ERROR']);
            const lastActivity = faker.date.recent({ days: 7 });
            const cpuUsage = faker.number.float({ min: 0, max: 100, fractionDigits: 2 });
            const memoryUsage = faker.number.float({ min: 0, max: 100, fractionDigits: 2 });
            const createdAt = faker.date.past({ years: 1 });
            const updatedAt = faker.date.between({ from: createdAt, to: new Date() });

            sql += `INSERT INTO servers (id, mc_network_id, server_group_id, persistent_server_id, serverhost_id, numerical_id, ip, port, min_memory, max_memory, max_players, player_count, properties, state, last_activity, cpu_usage, memory_usage, created_at, updated_at) VALUES ('${id}', '${networkId}', '${groupId}', NULL, ${serverhostId ? `'${serverhostId}'` : 'NULL'}, ${numericalId}, ${ip ? escapeSql(ip) : 'NULL'}, ${port || 'NULL'}, ${minMemory}, ${maxMemory}, ${maxPlayers}, ${playerCount}, ${formatJson(properties)}, ${escapeSql(state)}, '${lastActivity.toISOString()}', ${cpuUsage}, ${memoryUsage}, '${createdAt.toISOString()}', '${updatedAt.toISOString()}');\n`;

            serverCount++;
        }
    }
}

// Servers for persistent servers (one per persistent server)
for (const networkId of mcNetworkIds) {
    const persistents = persistentServerIds.get(networkId) || [];
    const hosts = serverhostIds.get(networkId) || [];

    for (const persistentId of persistents) {
        const id = generateUUID();
        const serverhostId = hosts.length > 0 ? faker.helpers.maybe(() => faker.helpers.arrayElement(hosts), { probability: 0.95 }) : null;
        const numericalId = faker.number.int({ min: 1000, max: 9999 });
        const ip = faker.helpers.maybe(() => faker.internet.ipv4(), { probability: 0.9 });
        const port = faker.helpers.maybe(() => faker.number.int({ min: 25565, max: 35565 }), { probability: 0.9 });
        const minMemory = faker.helpers.arrayElement([2048, 4096, 8192]);
        const maxMemory = minMemory * faker.number.int({ min: 2, max: 4 });
        const maxPlayers = faker.number.int({ min: 50, max: 500 });
        const playerCount = faker.number.int({ min: 0, max: maxPlayers });
        const properties = {
            gameMode: faker.helpers.arrayElement(['survival', 'creative', 'adventure']),
            difficulty: faker.helpers.arrayElement(['normal', 'hard']),
            pvp: faker.datatype.boolean(),
            persistent: true
        };
        const state = faker.helpers.arrayElement(['RUNNING', 'RUNNING', 'RUNNING', 'STARTING', 'STOPPING']); // More likely to be running
        const lastActivity = faker.date.recent({ days: 1 });
        const cpuUsage = faker.number.float({ min: 5, max: 80, fractionDigits: 2 });
        const memoryUsage = faker.number.float({ min: 10, max: 90, fractionDigits: 2 });
        const createdAt = faker.date.past({ years: 1 });
        const updatedAt = faker.date.between({ from: createdAt, to: new Date() });

        sql += `INSERT INTO servers (id, mc_network_id, server_group_id, persistent_server_id, serverhost_id, numerical_id, ip, port, min_memory, max_memory, max_players, player_count, properties, state, last_activity, cpu_usage, memory_usage, created_at, updated_at) VALUES ('${id}', '${networkId}', NULL, '${persistentId}', ${serverhostId ? `'${serverhostId}'` : 'NULL'}, ${numericalId}, ${ip ? escapeSql(ip) : 'NULL'}, ${port || 'NULL'}, ${minMemory}, ${maxMemory}, ${maxPlayers}, ${playerCount}, ${formatJson(properties)}, ${escapeSql(state)}, '${lastActivity.toISOString()}', ${cpuUsage}, ${memoryUsage}, '${createdAt.toISOString()}', '${updatedAt.toISOString()}');\n`;

        serverCount++;
    }
}

// Add summary comment
sql = `-- Summary:
-- Controllers: ${config.controllers}
-- MC Networks: ${config.mcNetworks}
-- MC Network Passwords: ${config.mcNetworks * config.passwordsPerNetwork}
-- Serverhosts: ${config.mcNetworks * config.serverhostsPerNetwork}
-- Blueprints: ${config.mcNetworks * config.blueprintsPerNetwork}
-- Server Groups: ${config.mcNetworks * config.serverGroupsPerNetwork}
-- Persistent Servers: ${config.mcNetworks * config.persistentServersPerNetwork}
-- Servers: ${serverCount}
-- Total records: ${config.controllers + config.mcNetworks + (config.mcNetworks * config.passwordsPerNetwork) + (config.mcNetworks * config.serverhostsPerNetwork) + (config.mcNetworks * config.blueprintsPerNetwork) + (config.mcNetworks * config.serverGroupsPerNetwork) + (config.mcNetworks * config.persistentServersPerNetwork) + serverCount}

` + sql;

// Write to file
fs.writeFileSync('test_data.sql', sql);
console.log(`Generated test data with ${serverCount} servers`);
console.log('Output written to test_data.sql');
console.log(`File size: ${(sql.length / 1024 / 1024).toFixed(2)} MB`);
