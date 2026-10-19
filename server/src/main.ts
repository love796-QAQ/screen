import Fastify from 'fastify';
import websocket from '@fastify/websocket';
import { z } from 'zod';

const app = Fastify({ logger: true });
await app.register(websocket);
const registrations = new Map<string, { publicKey: string; lastSeen: number; bound: boolean }>();

app.get('/healthz', async () => ({ ok: true }));
app.get('/api/v1/gateways/pending', async () => [...registrations].map(([gatewayId, v]) => ({ gatewayId, ...v })));
app.post('/api/v1/gateways/:gatewayId/bind', async (req, reply) => {
  const gatewayId = (req.params as {gatewayId:string}).gatewayId;
  const body = z.object({ canteenId: z.string().uuid(), allowedNetworks: z.array(z.string()).min(1) }).parse(req.body);
  const current = registrations.get(gatewayId); if (!current) return reply.code(404).send({error:'gateway_not_found'});
  registrations.set(gatewayId, {...current, bound:true});
  return { gatewayId, canteenId: body.canteenId, allowedNetworks: body.allowedNetworks, status:'bound' };
});
app.get('/agent/connect', { websocket: true }, (socket) => {
  socket.on('message', raw => { try { const m = z.object({type:z.string(), gatewayId:z.string(), publicKey:z.string().optional()}).parse(JSON.parse(raw.toString())); if (m.type==='REGISTER' && m.publicKey) registrations.set(m.gatewayId,{publicKey:m.publicKey,lastSeen:Date.now(),bound:registrations.get(m.gatewayId)?.bound===true}); } catch { socket.send(JSON.stringify({type:'ERROR',code:'invalid_frame'})); } });
});

await app.listen({ port: Number(process.env.PORT ?? 8080), host: '0.0.0.0' });
