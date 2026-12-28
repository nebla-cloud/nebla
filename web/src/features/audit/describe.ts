// Copyright (C) 2026 The Nebla contributors
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program.  If not, see <https://www.gnu.org/licenses/>.

import { formatDateTime } from '@/lib/format'
import { roleLabel } from '@/lib/roles'
import type { AuditEntry, AuditEvent, AuditTopic } from './queries'

// What happened, and the same as something in progress. {type} is the name of that resource; a part in [brackets] is
// left out when the entry has no such resource.
const events = {
  'server.create': ['Created server[ {server}]', 'creating server[ {server}]'],
  'server.update': ['Changed server[ {server}]', 'changing server[ {server}]'],
  'server.delete': ['Deleted server[ {server}]', 'deleting server[ {server}]'],
  'server.rebuild': ['Rebuilt server[ {server}]', 'rebuilding server[ {server}]'],
  'server.change_type': ['Resized server[ {server}]', 'resizing server[ {server}]'],
  'server.start': ['Powered on server[ {server}]', 'powering on server[ {server}]'],
  'server.stop': ['Powered off server[ {server}]', 'powering off server[ {server}]'],
  'server.shutdown': ['Shut down server[ {server}]', 'shutting down server[ {server}]'],
  'server.reboot': ['Rebooted server[ {server}]', 'rebooting server[ {server}]'],
  'server.reset': ['Reset server[ {server}]', 'resetting server[ {server}]'],
  'server.reset_password': [
    'Reset the root password[ of {server}]',
    'resetting the root password[ of {server}]',
  ],
  'server.enter_rescue': [
    'Put a server in rescue mode[: {server}]',
    'putting a server in rescue mode[: {server}]',
  ],
  'server.exit_rescue': [
    'Took a server out of rescue mode[: {server}]',
    'taking a server out of rescue mode[: {server}]',
  ],
  'server.attach_network': [
    'Attached a server to a network[: {server}, {network}]',
    'attaching a server to a network[: {server}, {network}]',
  ],
  'server.detach_network': [
    'Detached a server from a network[: {server}, {network}]',
    'detaching a server from a network[: {server}, {network}]',
  ],
  'server.sync_firewalls': [
    'Updated the firewall rules[ on {server}]',
    'updating the firewall rules[ on {server}]',
  ],
  'server.move': ['Moved server[ {server}] to another host', 'moving server[ {server}]'],
  'server.console_open': ['Opened the console[ of {server}]', 'opening the console[ of {server}]'],
  'volume.create': [
    'Created volume[ {volume}][ on {server}]',
    'creating volume[ {volume}][ on {server}]',
  ],
  'volume.update': ['Changed volume[ {volume}]', 'changing volume[ {volume}]'],
  'volume.delete': ['Deleted volume[ {volume}]', 'deleting volume[ {volume}]'],
  'volume.attach': [
    'Attached volume[ {volume}][ to {server}]',
    'attaching volume[ {volume}][ to {server}]',
  ],
  'volume.detach': [
    'Detached volume[ {volume}][ from {server}]',
    'detaching volume[ {volume}][ from {server}]',
  ],
  'volume.resize': ['Resized volume[ {volume}]', 'resizing volume[ {volume}]'],
  'snapshot.create': [
    'Took snapshot[ {snapshot}][ of {server}]',
    'taking snapshot[ {snapshot}][ of {server}]',
  ],
  'snapshot.import': ['Imported image[ {snapshot}]', 'importing image[ {snapshot}]'],
  'snapshot.update': ['Changed snapshot[ {snapshot}]', 'changing snapshot[ {snapshot}]'],
  'snapshot.delete': ['Deleted snapshot[ {snapshot}]', 'deleting snapshot[ {snapshot}]'],
  'snapshot.cancel_upload': [
    'Cancelled an image upload[: {snapshot}]',
    'cancelling an image upload[: {snapshot}]',
  ],
  'backup.create': ['Backed up server[ {server}]', 'backing up server[ {server}]'],
  'backup.restore': ['Restored a backup[ of {server}]', 'restoring a backup[ of {server}]'],
  'backup.delete': ['Deleted a backup[ of {server}]', 'deleting a backup[ of {server}]'],
  'floating_ip.create': [
    'Created floating IP[ {floating_ip}]',
    'creating floating IP[ {floating_ip}]',
  ],
  'floating_ip.update': [
    'Changed floating IP[ {floating_ip}]',
    'changing floating IP[ {floating_ip}]',
  ],
  'floating_ip.delete': [
    'Deleted floating IP[ {floating_ip}]',
    'deleting floating IP[ {floating_ip}]',
  ],
  'floating_ip.assign': [
    'Assigned floating IP[ {floating_ip}][ to {server}]',
    'assigning floating IP[ {floating_ip}][ to {server}]',
  ],
  'floating_ip.unassign': [
    'Unassigned floating IP[ {floating_ip}][ from {server}]',
    'unassigning floating IP[ {floating_ip}][ from {server}]',
  ],
  'primary_ip.create': ['Created primary IP[ {primary_ip}]', 'creating primary IP[ {primary_ip}]'],
  'primary_ip.update': ['Changed primary IP[ {primary_ip}]', 'changing primary IP[ {primary_ip}]'],
  'primary_ip.delete': ['Deleted primary IP[ {primary_ip}]', 'deleting primary IP[ {primary_ip}]'],
  'primary_ip.assign': [
    'Assigned primary IP[ {primary_ip}][ to {server}]',
    'assigning primary IP[ {primary_ip}][ to {server}]',
  ],
  'primary_ip.unassign': [
    'Unassigned primary IP[ {primary_ip}][ from {server}]',
    'unassigning primary IP[ {primary_ip}][ from {server}]',
  ],
  'network.create': ['Created network[ {network}]', 'creating network[ {network}]'],
  'network.update': ['Changed network[ {network}]', 'changing network[ {network}]'],
  'network.delete': ['Deleted network[ {network}]', 'deleting network[ {network}]'],
  'placement_group.create': [
    'Created placement group[ {placement_group}]',
    'creating placement group[ {placement_group}]',
  ],
  'placement_group.update': [
    'Changed placement group[ {placement_group}]',
    'changing placement group[ {placement_group}]',
  ],
  'placement_group.delete': [
    'Deleted placement group[ {placement_group}]',
    'deleting placement group[ {placement_group}]',
  ],
  'firewall.create': ['Created firewall[ {firewall}]', 'creating firewall[ {firewall}]'],
  'firewall.update': ['Changed firewall[ {firewall}]', 'changing firewall[ {firewall}]'],
  'firewall.delete': ['Deleted firewall[ {firewall}]', 'deleting firewall[ {firewall}]'],
  'firewall.set_rules': [
    'Changed the rules of a firewall[: {firewall}]',
    'changing the rules of a firewall[: {firewall}]',
  ],
  'firewall.apply': [
    'Applied firewall[ {firewall}][ to {server}]',
    'applying firewall[ {firewall}][ to {server}]',
  ],
  'firewall.remove': [
    'Removed firewall[ {firewall}][ from {server}]',
    'removing firewall[ {firewall}][ from {server}]',
  ],
  'ssh_key.create': ['Added SSH key[ {ssh_key}]', 'adding SSH key[ {ssh_key}]'],
  'ssh_key.update': ['Changed SSH key[ {ssh_key}]', 'changing SSH key[ {ssh_key}]'],
  'ssh_key.delete': ['Deleted SSH key[ {ssh_key}]', 'deleting SSH key[ {ssh_key}]'],
  'api_token.create': ['Created API token[ {api_token}]', 'creating API token[ {api_token}]'],
  'api_token.delete': ['Deleted API token[ {api_token}]', 'deleting API token[ {api_token}]'],
  'project.create': ['Created project[ {project}]', 'creating project[ {project}]'],
  'project.update': ['Changed project[ {project}]', 'changing project[ {project}]'],
  'project.delete': ['Deleted project[ {project}]', 'deleting project[ {project}]'],
  'project.quota_update': [
    'Changed the limits of a project[: {project}]',
    'changing the limits of a project[: {project}]',
  ],
  'member.add': ['Added a member[: {user}]', 'adding a member[: {user}]'],
  'member.update': [
    'Changed the role of a member[: {user}]',
    'changing the role of a member[: {user}]',
  ],
  'member.remove': ['Removed a member[: {user}]', 'removing a member[: {user}]'],
  'invite.create': ['Invited someone[: {invite}]', 'inviting someone[: {invite}]'],
  'invite.revoke': ['Revoked an invite[: {invite}]', 'revoking an invite[: {invite}]'],
  'invite.accept': ['Joined the project', 'joining the project'],
  'alert.create': ['Added alert[ {alert}]', 'adding alert[ {alert}]'],
  'alert.update': ['Changed alert[ {alert}]', 'changing alert[ {alert}]'],
  'alert.delete': ['Deleted alert[ {alert}]', 'deleting alert[ {alert}]'],
  'webhook.create': ['Added webhook[ {webhook}]', 'adding webhook[ {webhook}]'],
  'webhook.update': ['Changed webhook[ {webhook}]', 'changing webhook[ {webhook}]'],
  'webhook.delete': ['Deleted webhook[ {webhook}]', 'deleting webhook[ {webhook}]'],
  'webhook.rotate_secret': [
    'Replaced the signing secret[ of webhook {webhook}]',
    'replacing the signing secret[ of webhook {webhook}]',
  ],
  'webhook.test': ['Sent a test to webhook[ {webhook}]', 'sending a test to webhook[ {webhook}]'],
  'session.login': ['Signed in', 'signing in'],
  'session.logout': ['Signed out', 'signing out'],
  'user.create': ['Created an account[: {user}]', 'creating an account[: {user}]'],
  'user.update': ['Changed an account[: {user}]', 'changing an account[: {user}]'],
  'user.delete': ['Deleted an account[: {user}]', 'deleting an account[: {user}]'],
  'user.password_change': [
    'Changed the password[ for {user}]',
    'changing the password[ for {user}]',
  ],
  'user.password_reset': ['Reset the password[ for {user}]', 'resetting the password[ for {user}]'],
  'user.totp_enable': ['Turned on two-factor[ for {user}]', 'turning on two-factor[ for {user}]'],
  'user.totp_disable': [
    'Turned off two-factor[ for {user}]',
    'turning off two-factor[ for {user}]',
  ],
  'user.email_verify': [
    'Confirmed the email address[ for {user}]',
    'confirming the email address[ for {user}]',
  ],
  'user.sso_connect': [
    'Connected single sign-on[ for {user}]',
    'connecting single sign-on[ for {user}]',
  ],
  'user.sso_disconnect': [
    'Disconnected single sign-on[ for {user}]',
    'disconnecting single sign-on[ for {user}]',
  ],
  'passkey.create': ['Added passkey[ {passkey}]', 'adding passkey[ {passkey}]'],
  'passkey.update': ['Renamed passkey[ {passkey}]', 'renaming passkey[ {passkey}]'],
  'passkey.delete': [
    'Removed passkey[ {passkey}][ for {user}]',
    'removing passkey[ {passkey}][ for {user}]',
  ],
  'settings.update': ['Changed the panel settings', 'changing the panel settings'],
  'email_settings.update': ['Changed the email settings', 'changing the email settings'],
  'email_settings.delete': ['Removed the email settings', 'removing the email settings'],
  'sso_settings.update': [
    'Changed the single sign-on settings',
    'changing the single sign-on settings',
  ],
  'sso_settings.delete': [
    'Removed the single sign-on settings',
    'removing the single sign-on settings',
  ],
  'location.create': ['Added location[ {location}]', 'adding location[ {location}]'],
  'location.update': ['Changed location[ {location}]', 'changing location[ {location}]'],
  'location.delete': ['Deleted location[ {location}]', 'deleting location[ {location}]'],
  'location.sync_nodes': [
    'Refreshed the nodes[ of {location}]',
    'refreshing the nodes[ of {location}]',
  ],
  'node.update': [
    'Changed node[ {node}][ in {location}]',
    'changing node[ {node}][ in {location}]',
  ],
  'node.move_server': [
    'Moved server[ {server}] to another node',
    'moving server[ {server}] to another node',
  ],
  'node.empty': [
    'Ended emptying node[ {node}][ in {location}]',
    'emptying node[ {node}][ in {location}]',
  ],
  'node.empty_stop': [
    'Stopped emptying node[ {node}][ in {location}]',
    'stopping emptying node[ {node}][ in {location}]',
  ],
  'location_enrollment.create': [
    'Started a location setup[: {location_enrollment}]',
    'starting a location setup[: {location_enrollment}]',
  ],
  'location_enrollment.delete': [
    'Cancelled a location setup[: {location_enrollment}]',
    'cancelling a location setup[: {location_enrollment}]',
  ],
  'location_enrollment.token_create': [
    'Made a new setup command[ for {location_enrollment}]',
    'making a new setup command[ for {location_enrollment}]',
  ],
  'location_enrollment.finish': [
    'Finished a location setup[: {location_enrollment}]',
    'finishing a location setup[: {location_enrollment}]',
  ],
  'server_type.create': [
    'Created server type[ {server_type}]',
    'creating server type[ {server_type}]',
  ],
  'server_type.update': [
    'Changed server type[ {server_type}]',
    'changing server type[ {server_type}]',
  ],
  'server_type.delete': [
    'Deleted server type[ {server_type}]',
    'deleting server type[ {server_type}]',
  ],
  'image.create': ['Added image[ {image}]', 'adding image[ {image}]'],
  'image.update': ['Changed image[ {image}]', 'changing image[ {image}]'],
  'image.delete': ['Deleted image[ {image}]', 'deleting image[ {image}]'],
  'os_template.enable': [
    'Turned on system image[ {os_template}][ in {location}]',
    'turning on system image[ {os_template}][ in {location}]',
  ],
  'os_template.refresh': [
    'Started rebuilding system image[ {os_template}][ in {location}]',
    'rebuilding system image[ {os_template}][ in {location}]',
  ],
  'os_template.disable': [
    'Turned off system image[ {os_template}][ in {location}]',
    'turning off system image[ {os_template}][ in {location}]',
  ],
  'os_catalog.check': [
    'Asked for a check for system image updates',
    'asking for a check for system image updates',
  ],
  'ip_pool.create': [
    'Added IP pool[ {ip_pool}][ in {location}]',
    'adding IP pool[ {ip_pool}][ in {location}]',
  ],
  'ip_pool.update': [
    'Changed IP pool[ {ip_pool}][ in {location}]',
    'changing IP pool[ {ip_pool}][ in {location}]',
  ],
  'ip_pool.delete': [
    'Deleted IP pool[ {ip_pool}][ in {location}]',
    'deleting IP pool[ {ip_pool}][ in {location}]',
  ],
  'action.run': ['Ran a background task[ on {server}]', 'running a background task[ on {server}]'],
  'audit_log.export': ['Exported the audit log', 'exporting the audit log'],
} satisfies Record<AuditEvent, [done: string, doing: string]>

export const eventNames = Object.keys(events) as AuditEvent[]

const group = (key: string, label: string, types: string[], panel = false) => ({
  key,
  label,
  // Only the panel's own log has these.
  panel,
  // What a webhook that follows this group is saved with.
  topics: types as AuditTopic[],
  events: eventNames.filter((e) => types.includes(e.split('.')[0]!)),
})

// The choices of the event filter.
export const eventGroups = [
  group('servers', 'Servers', ['server', 'action']),
  group('volumes', 'Volumes', ['volume']),
  group('snapshots', 'Snapshots', ['snapshot']),
  group('backups', 'Backups', ['backup']),
  group('ips', 'IP addresses', ['floating_ip', 'primary_ip']),
  group('networks', 'Networks', ['network']),
  group('placement-groups', 'Placement groups', ['placement_group']),
  group('firewalls', 'Firewalls', ['firewall']),
  group('access', 'SSH keys and API tokens', ['ssh_key', 'api_token']),
  group('members', 'Members and invites', ['member', 'invite']),
  group('project', 'Projects', ['project']),
  group('alerts', 'Alerts', ['alert']),
  group('webhooks', 'Webhooks', ['webhook']),
  group('exports', 'Audit log exports', ['audit_log']),
  group('sign-ins', 'Sign-ins', ['session'], true),
  group('accounts', 'Accounts and passkeys', ['user', 'passkey'], true),
  group('settings', 'Panel settings', ['settings', 'email_settings', 'sso_settings'], true),
  group('locations', 'Locations', ['location', 'node', 'location_enrollment', 'ip_pool'], true),
  group(
    'catalog',
    'Server types and images',
    ['server_type', 'image', 'os_template', 'os_catalog'],
    true,
  ),
]

const fields: Record<string, string> = {
  actor_id: 'Person or token',
  actor_kind: 'Done by',
  api_tokens_revoked: 'API tokens revoked',
  audit_retention_days: 'Keep audit log for (days)',
  backup_keep: 'Backups to keep',
  ca_fingerprint: 'Certificate fingerprint',
  cidr: 'IP range',
  client_id: 'Client ID',
  delete_protected: 'Delete protection',
  disk_gb: 'Disk (GB)',
  dns: 'DNS',
  event: 'Events',
  image_imports: 'Image imports',
  insecure_tls: 'Skip certificate check',
  invites_revoked: 'Invites revoked',
  ip: 'IP address',
  ip_range: 'IP range',
  is_admin: 'Panel admin',
  iso_storage: 'ISO storage',
  max_backups: 'Backup limit',
  max_disk_gb: 'Disk limit (GB)',
  max_ips: 'IP address limit',
  max_memory_mb: 'Memory limit (MB)',
  max_networks: 'Network limit',
  max_servers: 'Server limit',
  max_snapshot_gb: 'Snapshot limit (GB)',
  max_snapshots: 'Snapshot limit',
  max_vcpu: 'vCPU limit',
  max_volume_gb: 'Volume limit (GB)',
  max_volumes: 'Volume limit',
  memory_mb: 'Memory (MB)',
  method: 'Signed in with',
  only: 'Only allow single sign-on',
  os_catalog_online: 'OS list from nebla.dev',
  os_flavor: 'System',
  os_version: 'System version',
  rebuild_protected: 'Rebuild protection',
  require_two_factor: 'Required two-factor',
  self_signup: 'Open sign-ups',
  signup_domains: 'Allowed email domains',
  token_id: 'Proxmox token',
  topics: 'Events',
  token_secret: 'Proxmox token secret',
  trust_email: "Trust the provider's email addresses",
  url: 'Address',
  vlan_tag: 'VLAN',
}

const values: Record<string, Record<string, string>> = {
  format: { csv: 'CSV', jsonl: 'JSON Lines' },
  method: { password: 'password', passkey: 'passkey', sso: 'single sign-on' },
  permission: { read: 'read', read_write: 'read and write' },
}

const errors: Record<string, string> = {
  failed: "It didn't work.",
  timed_out: 'It took too long.',
  unreachable: "The location couldn't be reached.",
  server_missing: "The server's machine is missing.",
  server_gone: 'The server no longer exists.',
  orphaned: 'It was interrupted.',
  firewall_unenforced: "Firewall rules can't be enforced at this location.",
  power_off_required: 'The server has to be powered off first.',
  release_pending: 'The address was still being released from its previous server.',
  shutdown_timeout: "The server didn't shut down in time.",
  move_failed: "The server couldn't be moved and is still where it was.",
  move_failed_off: "The server couldn't be moved and is switched off now.",
  move_not_started: "The server was moved but didn't start.",
  agent_disabled: 'The guest agent was off.',
  agent_unavailable: "The guest agent didn't respond.",
  agent_forbidden: "Password reset isn't enabled at this location.",
  unsupported_os: "It isn't supported for this operating system.",
  download_failed: "The image couldn't be downloaded.",
  image_too_large: "The image is too large for the project's snapshot space.",
  image_invalid: "The file isn't a valid disk image.",
  checksum_mismatch: "The file didn't match its checksum.",
  import_url_forbidden: "The image URL isn't allowed.",
  import_unavailable: "Image imports weren't available at this location.",
  quota_exceeded: "It didn't fit in the project's limits.",
  upload_interrupted: 'The upload stopped before the whole file arrived.',
  upload_cancelled: 'The upload was cancelled.',
  upload_failed: "The uploaded image couldn't be stored.",
  rescue_media_unavailable: 'Rescue media was unavailable.',
  rescue_recovery_required: 'The rescue operation was interrupted.',
  rescue_config_conflict: 'The boot configuration had changed.',
  rescue_unsupported: "Rescue mode isn't supported for this server.",
  invalid_credentials: 'Wrong password, or no such account.',
  invalid_code: 'The password was right, but the two-factor code was wrong.',
  passkey_failed: "The passkey didn't work.",
  email_verification_required: "The email address isn't confirmed yet.",
  sso_required: 'This panel only allows single sign-on.',
  sso_no_account: 'There is no Nebla account for this person.',
  sso_email_unverified: "The provider doesn't say the email address is confirmed.",
}

const upper = (s: string) => s.charAt(0).toUpperCase() + s.slice(1)
const words = (s: string) => upper(s.replace(/_/g, ' '))

function names(e: AuditEntry, type: string): string {
  return e.resources
    .filter((r) => r.type === type)
    .map((r) => {
      if (type === 'user' && e.actor.kind === 'user' && r.id === e.actor.id)
        return 'their own account'
      return r.name || (r.id ? `#${r.id}` : '')
    })
    .filter(Boolean)
    .join(', ')
}

function fill(template: string, e: AuditEntry): string {
  return template.replace(/\[(.*?)\]/g, (_, part: string) => {
    let missing = false
    const text = part.replace(/\{(\w+)\}/g, (_m, type: string) => {
      const n = names(e, type)
      missing ||= !n
      return n
    })
    return missing ? '' : text
  })
}

function clock(minutes: number): string {
  const two = (n: number) => String(n).padStart(2, '0')
  return `${two(Math.floor(minutes / 60))}:${two(minutes % 60)}`
}

function show(field: string, v: unknown): string {
  if (field.startsWith('max_') && v === 0) return 'no limit'
  if (v === undefined || v === null || v === '') return 'none'
  if (typeof v === 'boolean') return v ? 'on' : 'off'
  if (field === 'role') return roleLabel(v as Parameters<typeof roleLabel>[0]) ?? String(v)
  if (field === 'audit_retention_days' && v === 0) return 'forever'
  if (field.startsWith('backup_window_') && typeof v === 'number') return clock(v)
  if (field === 'since' || field === 'until') return formatDateTime(String(v))
  if (Array.isArray(v)) {
    const g = field === 'event' && eventGroups.find((x) => x.events.join() === v.join())
    return g ? g.label : some(v)
  }
  if (typeof v === 'object')
    return (
      Object.entries(v)
        .map(([k, x]) => (x === '' ? k : `${k}=${String(x)}`))
        .join(', ') || 'none'
    )
  return values[field]?.[String(v)] ?? String(v)
}

// What a webhook follows. No topics means all of them, also ones added later.
export function topicNames(topics: readonly string[]): string {
  if (!topics.length) return 'everything'
  const names = eventGroups.flatMap((g) => {
    const mine = g.topics.filter((t) => topics.includes(t))
    return mine.length === g.topics.length
      ? [g.label]
      : mine.map((t) => words(t).replace(/\bip\b/, 'IP'))
  })
  return some(names)
}

// The export has the whole list.
function some(list: unknown[]): string {
  const n = 5
  const text = list.slice(0, n).map(String).join(', ')
  return list.length > n ? `${text} and ${list.length - n} more` : text || 'none'
}

function detail(c: AuditEntry['changes'][number]): string {
  const label = fields[c.field] ?? words(c.field)
  if (c.secret) return `${label} changed`
  if (c.field === 'topics') {
    const now = topicNames((c.new ?? []) as string[])
    return c.old === undefined
      ? `${label}: ${now}`
      : `${label}: ${topicNames((c.old ?? []) as string[])} → ${now}`
  }
  if (c.old === undefined) return `${label}: ${show(c.field, c.new)}`
  if (Array.isArray(c.old) && Array.isArray(c.new)) {
    const was = c.old as unknown[]
    const now = c.new as unknown[]
    const parts = [
      ['added', now.filter((x) => !was.includes(x))] as const,
      ['removed', was.filter((x) => !now.includes(x))] as const,
    ].flatMap(([verb, list]) => (list.length ? [`${verb} ${some(list)}`] : []))
    return `${label}: ${parts.join('; ') || 'new order'}`
  }
  return `${label}: ${show(c.field, c.old)} → ${show(c.field, c.new)}`
}

const onSelf: Partial<Record<AuditEvent, [done: string, doing: string]>> = {
  'user.create': ['Created their own account', 'creating their own account'],
  'user.update': ['Changed their own account', 'changing their own account'],
  'user.delete': ['Deleted their own account', 'deleting their own account'],
  'member.update': ['Changed their own role', 'changing their own role'],
  'member.remove': ['Left the project', 'leaving the project'],
}

export function describe(e: AuditEntry): {
  text: string
  details: string[]
  error: string | null
} {
  const self =
    e.actor.kind === 'user' && e.resources.some((r) => r.type === 'user' && r.id === e.actor.id)
  const [done, doing] = (self && onSelf[e.event]) ||
    events[e.event] || [words(e.event.replace('.', ' ')), e.event]
  const text =
    e.outcome === 'succeeded'
      ? fill(done, e)
      : e.outcome === 'started'
        ? `Started ${fill(doing, e)}`
        : `${upper(fill(doing, e))} failed`
  return {
    text,
    details: e.changes.map(detail),
    error: e.error_code ? (errors[e.error_code] ?? `${words(e.error_code)}.`) : null,
  }
}
