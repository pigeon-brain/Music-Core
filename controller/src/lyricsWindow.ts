import type {Lyrics} from './TrackExtras';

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
