export type ListeningEvent = {
  event_id: string;
  asset_id: string;
  source: string;
  session_id: string;
  played_at: string;
  listened_seconds: number;
};
export function eventId() {
  const b = crypto.getRandomValues(new Uint8Array(16));
  b[6] = (b[6] & 15) | 64;
  b[8] = (b[8] & 63) | 128;
  const s = Array.from(b, (v) => v.toString(16).padStart(2, "0")).join("");
  return `${s.slice(0, 8)}-${s.slice(8, 12)}-${s.slice(12, 16)}-${s.slice(16, 20)}-${s.slice(20)}`;
}
export function newListening(asset_id: string) {
  return {
    asset_id,
    event_id: eventId(),
    session_id: eventId(),
    source: "web-controller",
    played_at: new Date().toISOString(),
    listened_seconds: 0,
    previousPosition: 0,
    previousWall: performance.now(),
    submitted: false,
  };
}
