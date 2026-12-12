type TimedLine = {time: number; text: string};
export type Lyrics = {source: string | null; synced: boolean; text: string; lines: TimedLine[]};

function isTimedLine(value: unknown): value is TimedLine {
  if (!value || typeof value !== 'object') return false;
  const {time, text} = value as Partial<TimedLine>;
  return typeof time === 'number' && Number.isFinite(time) && time >= 0 && typeof text === 'string';
}

export function decodeLyrics(value: unknown): Lyrics | null {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return null;
  const {source, synced, text, lines} = value as Record<string, unknown>;
  const label = typeof source === 'string' ? source : null;
  if (synced === true && Array.isArray(lines)) {
    const timed = lines.filter(isTimedLine);
    if (timed.length) return {source: label, synced: true, text: typeof text === 'string' ? text : '', lines: timed};
  }
  if (typeof text !== 'string') return null;
  if (synced === true && !text.trim() && (!Array.isArray(lines) || lines.length)) return null;
  return {source: label, synced: false, text, lines: []};
}

export type LyricParagraph = {time?: number; text: string};
export function lyricParagraphs(value: Lyrics): LyricParagraph[] {
  if (!value.synced) {
    const text = value.text.trim().replace(/\r\n?/g, '\n');
    return text ? text.split(/\n\s*\n/.test(text) ? /\n\s*\n/ : /\n/).map(text => ({text})) : [];
  }
  // A translation at the same timestamp belongs to the same paragraph.
  const paragraphs: LyricParagraph[] = [];
  for (const line of value.lines.filter(line => Number.isFinite(line.time) && line.time >= 0).sort((a,b) => a.time-b.time)) {
    const previous = paragraphs.at(-1);
    if (previous?.time === line.time) previous.text += `\n${line.text || '♪'}`;
    else paragraphs.push({time: line.time, text: line.text || '♪'});
  }
  return paragraphs;
}

export function lyricWindow(paragraphs: LyricParagraph[], position = -1) {
  let lo=0,hi=paragraphs.length;
  while(lo<hi){const mid=(lo+hi)>>>1;const time=paragraphs[mid].time;if(time!==undefined && time<=position)lo=mid+1;else hi=mid;}
  const active=lo-1;
  const start = Math.max(0, Math.min(Math.max(active, 0) - 2, paragraphs.length - 5));
  return {active, start, items: paragraphs.slice(start, start + 5)};
}

/** Positive offsets delay lyrics. Seeking and highlighting use the same clock. */
export function lyricSeekTime(time:number,offset:number,duration=Infinity){
  if(!Number.isFinite(time)||time<0)return null;
  return Math.max(0,Math.min(Number.isFinite(duration)&&duration>0?duration:Infinity,time+offset));
}
