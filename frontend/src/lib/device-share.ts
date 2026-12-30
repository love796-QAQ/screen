export interface BuildDeviceSharePayloadInput {
  isClientMode: boolean;
  gateway?: string;
  client?: string;
  subnet?: string;
  kind: 'gateway' | 'lan';
  targetIp: string;
  enableWeb: boolean;
  scheme: 'http' | 'https';
  webPort: string;
  enableSsh: boolean;
  sshPort: string;
  minutes: string;
  note: string;
}

export interface DeviceShareCreatePayload {
  gateway: string;
  target: string;
  webPort: number;
  webTls: boolean;
  sshPort: number;
  minutes: number;
  note: string;
  client?: string;
  subnet?: string;
}

export interface DeviceShareExpiryPayload {
  id: string;
  minutes: number;
}

export function buildDeviceSharePayload(input: BuildDeviceSharePayloadInput): DeviceShareCreatePayload {
  const isGwLocal = !input.isClientMode && input.kind === 'gateway';
  const payload: DeviceShareCreatePayload = {
    gateway: input.gateway || '',
    target: isGwLocal ? 'gateway' : input.targetIp.trim(),
    webPort: input.enableWeb ? (isGwLocal ? 80 : Number(input.webPort) || 80) : 0,
    webTls: input.enableWeb && !isGwLocal && input.scheme === 'https',
    sshPort: input.enableSsh ? (isGwLocal ? 22 : Number(input.sshPort) || 22) : 0,
    minutes: Number(input.minutes),
    note: input.note.trim(),
  };
  if (input.isClientMode) {
    payload.client = input.client || '';
    if (input.subnet) {
      payload.subnet = input.subnet;
    }
  }
  return payload;
}

export function buildDeviceShareExpiryPayload(id: string, minutes: number): DeviceShareExpiryPayload {
  return { id, minutes };
}
