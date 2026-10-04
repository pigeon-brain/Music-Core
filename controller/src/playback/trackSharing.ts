import {connectionRequest,playerConnection} from '../connectionBridge';
import {nativeRequest,NativeEndpoint} from './NativeEndpoint';
import {display} from '../types';
import type {Api,QueueEntry} from './types';
export function trackText(track:QueueEntry['track']){return [display(track.metadata.title),display(track.metadata.artist),display(track.metadata.album)].filter(v=>v&&v!=='—').join(' · ');}
export function mediaFilename(track:QueueEntry['track']){
 const codec=String(track.metadata.codec||'').toLowerCase(),extension=({flac:'flac',mp3:'mp3',aac:'m4a',alac:'m4a',vorbis:'ogg',opus:'opus',wav:'wav',pcm:'wav'} as Record<string,string>)[codec]||'audio';
 return `${display(track.metadata.title).replace(/[<>:"/\\|?*\x00-\x1f]/g,'_').slice(0,120)||'music'}.${extension}`;
}
export async function shareTrack(track:QueueEntry['track']){
 const text=trackText(track);
 if(NativeEndpoint.present()){await nativeRequest('share-text',{text});return '공유 창을 열었습니다.';}
 if(window.MusicCoreHost){await connectionRequest('copy-text',{text});return '곡 정보를 복사했습니다.';}
 if(navigator.share){await navigator.share({title:display(track.metadata.title),text});return '';}
 await navigator.clipboard.writeText(text);return '곡 정보를 복사했습니다.';
}
export async function webSearch(track:QueueEntry['track']){
 const url='https://www.google.com/search?q='+encodeURIComponent(`${display(track.metadata.artist)} ${display(track.metadata.title)}`.slice(0,400));
 if(NativeEndpoint.present())await nativeRequest('open-external',{url});else if(window.MusicCoreHost)await connectionRequest('open-external',{url});else window.open(url,'_blank','noopener,noreferrer');
}
export async function shareFile(api:Api,track:QueueEntry['track']){
 const filename=mediaFilename(track);
 if(NativeEndpoint.present()){const r=await nativeRequest<{cancelled?:boolean}>('share-file',{id:track.id,filename,spec:track.metadata.provider_media},undefined,120000);return r.cancelled?'':'파일 공유 창을 열었습니다.';}
 if(window.MusicCoreHost){const r=await connectionRequest<{cancelled?:boolean}>('share-file',{id:track.id,filename,spec:track.metadata.provider_media});return r.cancelled?'':'원본 파일을 저장했습니다. 이 파일을 첨부해 공유하세요.';}
 // Browsers that cannot share files download directly: no full-song allocation or retained cache.
 if(!navigator.canShare?.({files:[new File([''],'test.audio')]})){
  const url=playerConnection?.kind==='subsonic'?`/subsonic-stream?id=${encodeURIComponent(track.id)}&download=1`:(await api<{url:string}>(`/assets/${track.id}/playback-ticket`,'POST')).url;
  const link=document.createElement('a');link.href=url;link.download=filename;link.rel='noreferrer';link.click();return '원본 다운로드를 시작했습니다. 다운로드한 파일을 공유하세요.';
 }
 const url=playerConnection?.kind==='subsonic'?`/subsonic-stream?id=${encodeURIComponent(track.id)}&download=1`:(await api<{url:string}>(`/assets/${track.id}/playback-ticket`,'POST')).url;
 const response=await fetch(url,{redirect:'error',signal:AbortSignal.timeout(60000)});if(!response.ok)throw Error('원본 파일을 가져오지 못했습니다.');
 const limit=64*1024*1024;if(Number(response.headers.get('content-length'))>limit){await response.body?.cancel();throw Error('브라우저 파일 공유는 64MiB까지 지원합니다.');}
 const reader=response.body!.getReader(),chunks:Uint8Array<ArrayBuffer>[]=[];let size=0;
 try{while(true){const {done,value}=await reader.read();if(done)break;size+=value.byteLength;if(size>limit)throw Error('브라우저 파일 공유는 64MiB까지 지원합니다.');chunks.push(value);}}
 finally{await reader.cancel();reader.releaseLock();}
 const file=new File(chunks,filename,{type:response.headers.get('content-type')?.split(';')[0]||'application/octet-stream'});if(!navigator.canShare({files:[file]}))throw Error('이 브라우저에서 해당 파일을 공유할 수 없습니다.');
 await navigator.share({files:[file],title:display(track.metadata.title)});return '';
}
