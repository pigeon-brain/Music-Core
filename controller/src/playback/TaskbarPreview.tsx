import {useContext,useEffect,useRef} from 'react';
import {ArtworkAuth,ArtworkUser} from '../Artwork';
import {acquireArtwork} from '../artworkCache';
import {display} from '../types';
import {stateLabel} from './types';
import type {PlaybackClient} from './usePlayback';
import {drawTaskbarCard,rgbaToBgra} from './taskbarCard';

type Request={id: number;width: number;height: number};
type TaskbarBridge={update: (value: {key: string;title: string;artist: string;playing: boolean;enabled: boolean})=>Promise<unknown>;
  reset: ()=>Promise<unknown>;
  onRequest: (listener: (request: Request)=>void)=>()=>void;
  onCommand: (listener: (action: string)=>void)=>()=>void;
  respond: (id: number,pixels: Uint8Array)=>void};
declare global {interface Window {MusicCoreTaskbar?: TaskbarBridge;}}

export default function TaskbarPreview({client,run}: {client: PlaybackClient;run: (work: ()=>Promise<unknown>)=>void}) {
  const token=useContext(ArtworkAuth),user=useContext(ArtworkUser);
  const current=useRef({client,token,user,run});current.current={client,token,user,run};
  const seed=useRef({key:'',position:0,time:performance.now()});
  const state=client.state,track=state?.current?.track;
  const playing=state?.desired_state==='playing'&&!!state.output.connected;
  const enabled=!!track&&client.connected&&!client.busy;
  const title=track?display(track.metadata.title):'',artist=track?display(track.metadata.artist):'';
  const key=`${state?.id||''}:${state?.playback_id||''}:${state?.current_entry_id||''}:${state?.observed_state||''}`;
  const speed=state?.output.id===client.clientId?client.tools.state.speed:1;
  const positionKey=`${key}:${state?.position}:${state?.transport_revision}:${state?.seek_revision}:${state?.observed_state}:${speed}`;
  if(seed.current.key!==positionKey)seed.current={key:positionKey,position:state?.position||0,time:performance.now()};
  useEffect(()=>{
    void window.MusicCoreTaskbar?.update({key,title,artist,playing,enabled}).catch(()=>{});
  },[key,title,artist,playing,enabled]);
  useEffect(()=>{
    const bridge=window.MusicCoreTaskbar;if(!bridge)return;
    let revision=0,alive=true;
    const leases=new Set<()=>void>();
    const unsubscribeCommand=bridge.onCommand(action=>{
      const value=current.current;
      if(!value.client.connected||value.client.busy||!value.client.state?.current)return;
      if(action==='previous'||action==='play'||action==='pause'||action==='next'||action==='stop')value.run(()=>value.client.act(action));
    });
    const unsubscribeRequest=bridge.onRequest(request=>{
      if(!Number.isInteger(request.id)||!Number.isInteger(request.width)||!Number.isInteger(request.height)||request.width<1||request.height<1||request.width>360||request.height>180)return;
      const own=++revision,value=current.current,state=value.client.state,track=state?.current?.track;
      const duration=Number(track?.metadata.duration)||0;
      const speed=state?.output.id===value.client.clientId?value.client.tools.state.speed:1;
      const snapshot=value.client.positionSnapshot?.();
      const elapsed=state?.output.connected&&state.observed_state==='playing'?(performance.now()-(snapshot?.receivedAt??seed.current.time))/1000*speed:0;
      const position=Math.min(duration||Infinity,Math.max(0,value.client.localPosition?.()??(snapshot?.state?.position??seed.current.position)+elapsed));
      const card={title:track?display(track.metadata.title):'',artist:track?display(track.metadata.artist):'',album:track?display(track.metadata.album):'',
        label:!value.client.connected?'연결 끊김':state?stateLabel[state.observed_state]:'연결 중',position,duration};
      const canvas=document.createElement('canvas');canvas.width=request.width;canvas.height=request.height;
      const send=(image?: CanvasImageSource)=>{
        if(!alive||revision!==own)return;
        drawTaskbarCard(canvas,card,image);
        const pixels=canvas.getContext('2d')?.getImageData(0,0,canvas.width,canvas.height);
        if(pixels)bridge.respond(request.id,rgbaToBgra(pixels.data));
      };
      send(); // The OS always gets a card immediately, even on a slow cover fetch.
      if(!track)return;
      const lease=acquireArtwork(`/api/assets/${encodeURIComponent(track.id)}/artwork?size=384`,value.token,value.user,384);
      leases.add(lease.release);
      void lease.loaded.then(async source=>{
        if(!source||!alive||revision!==own)return;
        const image=new Image();image.src=source;
        try{await image.decode();send(image);}finally{image.src='';}
      }).catch(()=>{}).finally(()=>{lease.release();leases.delete(lease.release);});
    });
    return()=>{alive=false;++revision;unsubscribeRequest();unsubscribeCommand();for(const release of leases)release();void bridge.reset().catch(()=>{});};
  },[]);
  return null;
}
