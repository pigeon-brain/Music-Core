import type {QueueEntry} from './types';
export type IndexedQueueEntry={entry:QueueEntry;index:number};
const normalize=(value:unknown):string=>(Array.isArray(value)?value.join(' '):String(value??'')).normalize('NFKC').toLocaleLowerCase();
export function searchQueue(entries:QueueEntry[],query:string):IndexedQueueEntry[] {
  const terms=normalize(query).trim().split(/\s+/).filter(Boolean);
  const result:IndexedQueueEntry[]=[];
  entries.forEach((entry,index)=>{
    const metadata=entry.track.metadata;
    const text=[metadata.title,metadata.artist,metadata.album,metadata.album_artist].map(normalize).join(' ');
    if(terms.every(term=>text.includes(term)))result.push({entry,index});
  });
  return result;
}
