import {LyricsContent, type Lyrics} from '../TrackExtras';
import type {PlaybackClient} from './usePlayback';
import {usePlaybackPosition} from './usePlaybackPosition';
import {lyricAssetKey} from './lyricOffset';

/** Playback ticks update five lyric paragraphs, not the album and queue lists. */
export default function PlaybackLyrics({client,data,run,focus=false}:{client:PlaybackClient;data:{value:Lyrics|null;error:string};run:(work:()=>Promise<unknown>)=>void;focus?:boolean}) {
 const position=usePlaybackPosition(client,!!data.value?.synced);
 return <LyricsContent {...data} preview={!focus} responsive assetKey={lyricAssetKey(client.state?.current?.track)} duration={Number(client.state?.current?.track.metadata.duration)} position={position} seek={position=>run(()=>client.act('seek',{position}))}/>;
}
