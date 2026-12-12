import type {QueueEntry} from './types';
export type IndexedQueueEntry={entry:QueueEntry;index:number};
const normalize=(value:unknown):string=>(Array.isArray(value)?value.join(' '):String(value??'')).normalize('NFKC').toLocaleLowerCase();

export function createQueueSearch(entries:readonly QueueEntry[]) {
  // Each queue snapshot owns its search text. Opening the list does not index
  // anything; subsequent edits reuse the text until the queue changes.
  let corpus:string[]|undefined;
  return (query:string):IndexedQueueEntry[]=>{
    const terms=normalize(query).trim().split(/\s+/).filter(Boolean);
    if(!terms.length)return entries.map((entry,index)=>({entry,index}));
    const text=corpus??=entries.map(({track:{metadata}})=>
      [metadata.title,metadata.artist,metadata.album,metadata.album_artist].map(normalize).join(' '));
    const result:IndexedQueueEntry[]=[];
    entries.forEach((entry,index)=>{
      if(terms.every(term=>text[index].includes(term)))result.push({entry,index});
    });
    return result;
  };
}
