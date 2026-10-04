import {Folder,Globe,HardDrive,Music2,Server} from 'lucide-react';
import './sourceLogos.css';
import plexLogo from './assets/source-logos/plex.svg?url';
import embyLogo from './assets/source-logos/emby.svg?url';
import jellyfinLogo from './assets/source-logos/jellyfin.svg?url';
import subsonicLogo from './assets/source-logos/opensubsonic.svg?url';
import audiobookshelfLogo from './assets/source-logos/audiobookshelf.png?url';
import kodiLogo from './assets/source-logos/kodi.svg?url';
import onedriveLogo from './assets/source-logos/onedrive.svg?url';
import boxLogo from './assets/source-logos/box.svg?url';
import pcloudLogo from './assets/source-logos/pcloud.png?url';
import driveLogo from './assets/source-logos/google-drive.png?url';
import dropboxLogo from './assets/source-logos/dropbox.svg?url';
export type SourceKind='core'|'subsonic'|'plex'|'emby'|'jellyfin'|'audiobookshelf'|'kodi'|'webdav'|'onedrive'|'gdrive'|'dropbox'|'box'|'pcloud';
export type SourceOptions={userId?:string;libraryId?:string;rootPath?:string;region?:string};
type SourceChoice={id:SourceKind|'smb'|'files'|'local';name:string;group:'미디어 서버'|'클라우드 저장소'|'네트워크 공유'|'이 기기';color:string;auth?:'password'|'token';url?:string};
export const sourceChoices:SourceChoice[]=[
 {id:'core',name:'Music Core',group:'미디어 서버',color:'#7556d8',auth:'token'},
 {id:'plex',name:'Plex',group:'미디어 서버',color:'#e5a00d',auth:'token'},
 {id:'emby',name:'Emby',group:'미디어 서버',color:'#52b54b',auth:'password'},
 {id:'jellyfin',name:'Jellyfin',group:'미디어 서버',color:'#8261ce',auth:'password'},
 {id:'subsonic',name:'(Open) Subsonic',group:'미디어 서버',color:'#cc9a00',auth:'password'},
 {id:'audiobookshelf',name:'Audiobookshelf',group:'미디어 서버',color:'#9b782b',auth:'password'},
 {id:'kodi',name:'Kodi',group:'미디어 서버',color:'#16b2d5',auth:'password'},
 {id:'onedrive',name:'OneDrive',group:'클라우드 저장소',color:'#1686c5',auth:'token',url:'https://graph.microsoft.com'},
 {id:'box',name:'Box',group:'클라우드 저장소',color:'#0061d5',auth:'token',url:'https://api.box.com'},
 {id:'pcloud',name:'pCloud',group:'클라우드 저장소',color:'#15a5ad',auth:'token',url:'https://api.pcloud.com'},
 {id:'gdrive',name:'Google Drive',group:'클라우드 저장소',color:'#209653',auth:'token',url:'https://www.googleapis.com'},
 {id:'dropbox',name:'Dropbox',group:'클라우드 저장소',color:'#0061fe',auth:'token',url:'https://api.dropboxapi.com'},
 {id:'webdav',name:'WebDAV',group:'네트워크 공유',color:'#737b87',auth:'password'},
 {id:'smb',name:'Samba · SMB',group:'네트워크 공유',color:'#7654ad'},
 {id:'files',name:'음악 폴더',group:'이 기기',color:'#827053'},
 {id:'local',name:'이 기기의 Core',group:'이 기기',color:'#7556d8'},
];
export const isSourceKind=(kind:string):kind is SourceKind=>sourceChoices.some(c=>c.id===kind&&!!c.auth);
export const isCloudKind=(kind:string)=>sourceChoices.some(c=>c.id===kind&&c.group==='클라우드 저장소');
// Existing upstream assets, bundled locally. Their URLs, hashes and licenses are
// recorded in public/assets/source-logos/provenance.json.
const sourceLogos:Partial<Record<SourceKind,{url:string;monochrome?:boolean}>>={
 plex:{url:plexLogo,monochrome:true},emby:{url:embyLogo,monochrome:true},
 jellyfin:{url:jellyfinLogo},subsonic:{url:subsonicLogo,monochrome:true},
 audiobookshelf:{url:audiobookshelfLogo},kodi:{url:kodiLogo,monochrome:true},
 onedrive:{url:onedriveLogo},box:{url:boxLogo,monochrome:true},
 pcloud:{url:pcloudLogo},gdrive:{url:driveLogo},dropbox:{url:dropboxLogo,monochrome:true},
};
export function SourceIcon({kind,size=28}:{kind:string;size?:number}){
 const choice=sourceChoices.find(c=>c.id===kind),color=choice?.color||'#827399';
 const logo=sourceLogos[kind as SourceKind];
 if(logo){
  const style={width:size,height:size};
  return logo.monochrome
   ? <span className="source-logo source-logo--mask" aria-hidden="true" style={{...style,backgroundColor:color,maskImage:`url("${logo.url}")`,WebkitMaskImage:`url("${logo.url}")`}}/>
   : <img className="source-logo" src={logo.url} width={size} height={size} alt="" aria-hidden="true" draggable={false}/>;
 }
 const Icon=kind==='webdav'?Globe:kind==='smb'||kind==='files'?Folder:kind==='local'?HardDrive:kind==='core'?Music2:Server;
 return <Icon size={size} color={color} aria-hidden="true" style={{flexShrink:0}}/>;
}
export function SourceChooser({choose,busy,localSupported,fileSupported}:{choose:(id:SourceChoice['id'])=>void;busy:boolean;localSupported?:boolean;fileSupported?:boolean}){
 return <div className="source-chooser"><h2>사용할 음악 소스를 선택하세요</h2>{(['미디어 서버','클라우드 저장소','네트워크 공유','이 기기'] as const).map(group=>{
  const choices=sourceChoices.filter(c=>c.group===group&&(c.id!=='local'||localSupported)&&(c.id!=='files'||fileSupported));
  return !!choices.length&&<section key={group}><h3>{group}</h3><div className="source-choice-grid">{choices.map(c=><button type="button" key={c.id} disabled={busy} onClick={()=>choose(c.id)}><SourceIcon kind={c.id}/><span>{c.name}</span></button>)}</div></section>;
 })}<p className="settings-note">첫 연결 후에도 설정 → 미디어 소스에서 다른 소스를 추가하거나 전환할 수 있습니다.</p></div>;
}
