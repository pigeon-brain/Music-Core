const {readBoundedText,discardResponse}=require('./bounded-response.cjs');
const {serverURL}=require('./subsonic-client.cjs');
const kinds=new Set(['plex','emby','jellyfin','audiobookshelf','kodi','webdav','onedrive','gdrive','dropbox','box','pcloud']);
const clouds={onedrive:'https://graph.microsoft.com',gdrive:'https://www.googleapis.com',dropbox:'https://api.dropboxapi.com',box:'https://api.box.com',pcloud:'https://api.pcloud.com'};
const privateKeys=/^(authorization|proxy-authorization|cookie|host|connection|content-length|transfer-encoding|x-plex-token|x-emby-token|x-mediabrowser-token)$/i;
const credentialKeys=/^(access_?token|refresh_?token|token|api_key|apikey|auth|password|x-plex-token)$/i;
function sourceURL(kind,value,source={}){
 if(!kinds.has(kind))throw Error('지원하지 않는 음악 소스입니다.');
 if(clouds[kind]){const base=kind==='pcloud'&&source.region==='eu'?'https://eapi.pcloud.com':clouds[kind];if(value&&serverURL(value)!==base)throw Error('클라우드 서비스의 공식 API 주소를 사용하세요.');return base;}
 return serverURL(value);
}
function descriptor(item,spec={}){
 if(!kinds.has(item.kind)||typeof spec.path!=='string'||spec.path.length>8192||!spec.path.startsWith('/')||spec.path.startsWith('//')||/[\\\r\n\0?#]/.test(spec.path))throw Error('소스 요청 경로를 확인하세요.');
 let decoded;try{decoded=decodeURIComponent(spec.path);}catch{throw Error('소스 요청 경로를 확인하세요.');}
 if(decoded.split('/').some(p=>p==='..'||p==='.')||decoded.includes('\\'))throw Error('소스 요청 경로를 확인하세요.');
 const base=sourceURL(item.kind,item.url,item.source),url=new URL(base+spec.path),method=spec.method||'GET';
 if(!['GET','HEAD','POST','PUT','PATCH','DELETE','PROPFIND','OPTIONS'].includes(method))throw Error('지원하지 않는 소스 요청 방식입니다.');
 for(const [key,value] of Object.entries(spec.query||{})){if(credentialKeys.test(key))throw Error('인증 정보는 소스 요청에 넣을 수 없습니다.');if(value!==undefined&&value!==null){if(typeof value==='object')throw Error('소스 요청 매개변수를 확인하세요.');url.searchParams.set(key,String(value));}}
 const headers=new Headers();for(const [key,value]of Object.entries(spec.headers||{})){if(privateKeys.test(key)||!['depth','content-type','dropbox-api-arg','range','if-range','x-emby-authorization'].includes(key.toLowerCase())||String(value).length>8192)throw Error('소스 요청 헤더를 확인하세요.');if(key.toLowerCase()==='x-emby-authorization'&&/\btoken\s*=/i.test(String(value)))throw Error('인증 헤더를 확인하세요.');headers.set(key,String(value));}
 if(item.kind==='plex')headers.set('Accept','application/json');
 let body;if(spec.body!==undefined){body=typeof spec.body==='string'?spec.body:JSON.stringify(spec.body);if(Buffer.byteLength(body)>1024*1024)throw Error('소스 요청이 너무 큽니다.');if(typeof spec.body!=='string')headers.set('Content-Type','application/json');if(['GET','HEAD'].includes(method))throw Error('소스 요청 본문을 확인하세요.');}
 // Dropbox has a separate content API, selected only for its two content routes.
 if(item.kind==='dropbox'&&['/2/files/download','/2/files/get_thumbnail_v2'].includes(spec.path))url.hostname='content.dropboxapi.com';
 return {url,method,headers,body};
}
function authentication(item,secret,headers){
 if(!secret)return;
 if(item.kind==='plex')headers.set('X-Plex-Token',secret);
 else if(['jellyfin','emby'].includes(item.kind))headers.set('X-Emby-Token',secret);
 else if(['kodi','webdav'].includes(item.kind)){if(!item.username||item.username.includes(':'))throw Error('사용자 이름을 확인하세요.');headers.set('Authorization','Basic '+Buffer.from(item.username+':'+secret).toString('base64'));}
 else headers.set('Authorization','Bearer '+secret);
}
async function raw(item,secret,spec,options={}){
 const request=descriptor(item,spec);authentication(item,secret,request.headers);
 const pinned={...item,url:request.url.origin};
 if(options.cache==='no-store'){request.headers.set('Cache-Control','no-store');request.headers.set('Pragma','no-cache');pinned.transport={...item.transport,headers:(item.transport?.headers||[]).filter(row=>!['cache-control','pragma'].includes(row.name.toLowerCase()))};}
 return require('./connection-http.cjs').request(pinned,secret,request.url,{method:request.method,headers:request.headers,...(request.body!==undefined?{body:request.body}:{}),signal:options.signal||(options.media?undefined:AbortSignal.timeout(20000)),redirect:options.media?'manual':'error',...(options.cache?{cache:options.cache}:{})},options.fetcher);
}
async function request(item,secret,spec,options={}){
 const response=await raw(item,secret,spec,options);if(!response.ok){await discardResponse(response);throw Object.assign(Error('음악 소스 요청 실패 ('+response.status+').'),{status:response.status});}
 const text=await readBoundedText(response);if(spec.response==='text')return options.private?text:publicData(text,secret);
 let data;try{data=JSON.parse(text);}catch{throw Error('음악 소스 응답이 올바르지 않습니다.');}
 if(item.kind==='pcloud'&&data.result!==0)throw Error('pCloud 인증 또는 요청에 실패했습니다.');
 if(item.kind==='kodi'&&data.error)throw Error('Kodi 요청에 실패했습니다.');
 return options.private?data:publicData(data,secret);
}
function publicData(value,secret){
 if(Array.isArray(value))return value.map(entry=>publicData(entry,secret));
 if(value&&typeof value==='object')return Object.fromEntries(Object.entries(value).filter(([key])=>!credentialKeys.test(key)).map(([key,entry])=>[key,publicData(entry,secret)]));
 if(typeof value==='string'&&secret&&value.includes(secret))return value.split(secret).join('[redacted]');return value;
}
async function authenticate(item,secret){
 if(!secret&&!['kodi','webdav'].includes(item.kind))throw Error('로그인 정보를 입력하세요.');
 if(item.kind==='plex'){
  const sections=await request(item,secret,{path:'/library/sections'}),music=(sections.MediaContainer?.Directory||[]).filter(section=>section.type==='artist');
  const selected=item.source?.libraryId?music.find(section=>String(section.key)===item.source.libraryId):music[0];
  if(!selected?.key)throw Error(item.source?.libraryId?'Plex 음악 라이브러리 ID를 확인하세요.':'Plex 서버에서 음악 라이브러리를 찾지 못했습니다.');
  return {secret,auth:'token',source:{...item.source,libraryId:String(selected.key)}};
 }
 if(['jellyfin','emby'].includes(item.kind)){
  if(item.auth==='password'){
   if(!item.username||!secret)throw Error('사용자 이름과 비밀번호를 입력하세요.');
   const login=await request({...item,auth:'token'},'',{path:'/Users/AuthenticateByName',method:'POST',body:{Username:item.username,Pw:secret},headers:{'X-Emby-Authorization':'MediaBrowser Client="MusicCore", Device="Desktop", DeviceId="music-core-desktop", Version="1.0"'}},{private:true});
   if(!login.AccessToken||!login.User?.Id)throw Error('서버 로그인 응답을 확인하세요.');return {secret:login.AccessToken,auth:'token',source:{...item.source,userId:login.User.Id}};
  }
  const me=await request(item,secret,{path:'/Users/Me'});if(!me.Id)throw Error('서버 사용자 응답을 확인하세요.');return {secret,auth:'token',source:{...item.source,userId:me.Id}};
 }
 if(item.kind==='audiobookshelf'){
  const me=item.auth==='password'?await request(item,'',{path:'/login',method:'POST',body:{username:item.username,password:secret}},{private:true}):await request(item,secret,{path:'/api/me'},{private:true});
  const user=me.user||me;if(item.auth==='password'){secret=user.accessToken||user.token||me.accessToken||me.token;if(!secret)throw Error('서버 로그인 응답을 확인하세요.');}if(!user.id)throw Error('서버 사용자 응답을 확인하세요.');return {secret,auth:'token',source:{...item.source,userId:user.id}};
 }
 const probe={kodi:{path:'/jsonrpc',method:'POST',body:{jsonrpc:'2.0',id:1,method:'JSONRPC.Ping'}},webdav:{path:'/',method:'PROPFIND',headers:{Depth:'0'},response:'text'},onedrive:{path:'/v1.0/me/drive/root'},gdrive:{path:'/drive/v3/about',query:{fields:'user'}},dropbox:{path:'/2/users/get_current_account',method:'POST',body:null},box:{path:'/2.0/users/me'},pcloud:{path:'/userinfo'}}[item.kind];
 await request(item,secret,probe);return {secret,auth:['kodi','webdav'].includes(item.kind)?'password':'token',source:item.source};
}
function allowedMedia(item,url){
 const base=new URL(item.url);if(url.origin===base.origin)return true;
 if(url.protocol!=='https:'||url.username||url.password)return false;
 const domains={onedrive:['1drv.com','sharepoint.com','onedrive.com','onedrive.live.com'],box:['boxcloud.com','box.com'],gdrive:['googleusercontent.com','googleapis.com'],dropbox:['dropboxusercontent.com','dropboxapi.com'],pcloud:['pcloud.com','pcloud.link']}[item.kind]||[];
 return domains.some(domain=>url.hostname===domain||url.hostname.endsWith('.'+domain));
}
async function externalMedia(item,url,options){
 const target=new URL(url);if(!allowedMedia(item,target))throw Error('허용되지 않은 미디어 주소입니다.');
 if(target.origin===new URL(item.url).origin)throw Error('미디어 요청 경로를 확인하세요.');
 const headers=new Headers(options.headers);if(options.cache==='no-store'){headers.set('Cache-Control','no-store');headers.set('Pragma','no-cache');}
 return (options.fetcher||global.fetch)(target,{method:options.method||'GET',headers,redirect:'manual',signal:options.signal,...(options.cache?{cache:options.cache}:{})});
}
async function media(item,secret,spec,options={}){
 let resolved=spec;
 if(spec.resolve==='plex'&&item.kind==='plex'){
  const data=await request(item,secret,{path:'/library/metadata/'+encodeURIComponent(spec.id)},options),key=data.MediaContainer?.Metadata?.[0]?.Media?.[0]?.Part?.[0]?.key;
  if(!key)throw Error('Plex 원본 파일을 찾을 수 없습니다.');resolved={path:key};
 }else if(spec.resolve==='kodi'&&item.kind==='kodi'){
  let file=spec.id;if(/^\d+$/.test(String(spec.id))){const song=await request(item,secret,{path:'/jsonrpc',method:'POST',body:{jsonrpc:'2.0',id:1,method:'AudioLibrary.GetSongDetails',params:{songid:Number(spec.id),properties:['file']}}},options);file=song.result?.songdetails?.file;}
  const download=await request(item,secret,{path:'/jsonrpc',method:'POST',body:{jsonrpc:'2.0',id:1,method:'Files.PrepareDownload',params:{path:file}}},options);
  if(download.result?.protocol!=='http'||!download.result?.details?.path)throw Error('Kodi 다운로드 경로를 확인하세요.');resolved={path:'/'+download.result.details.path.replace(/^\//,'')};
 }else if(spec.resolve==='audiobookshelf'&&item.kind==='audiobookshelf'){
  const [itemId,ino]=String(spec.id).split('::');if(!itemId||!ino)throw Error('AudioBookshelf 파일 ID를 확인하세요.');
  const data=await request(item,secret,{path:'/api/items/'+encodeURIComponent(itemId),query:{expanded:1}},options),tracks=data.media?.tracks||data.media?.audioFiles||[];
  const track=tracks.find(value=>String(value.metadata?.ino||value.ino)===ino)||tracks.find(value=>String(value.index)===ino);
  if(!track)throw Error('AudioBookshelf 음원 파일을 찾을 수 없습니다.');
  const content=track.contentUrl||'/s/item/'+encodeURIComponent(itemId)+'/'+String(track.metadata?.relPath||'').split('/').map(encodeURIComponent).join('/');
  if(!track.contentUrl&&!track.metadata?.relPath)throw Error('AudioBookshelf 음원 경로를 확인하세요.');resolved={path:content};
 }else if(spec.resolve==='pcloud'&&item.kind==='pcloud'){
  const link=await request(item,secret,{path:'/getfilelink',query:{fileid:spec.id}},options);const host=link.hosts?.[0];if(!host||!link.path||!/^[a-z0-9.-]+$/i.test(host))throw Error('pCloud 다운로드 경로를 확인하세요.');
  return follow(item,secret,await externalMedia(item,'https://'+host+link.path,options),options);
 }
 const headers={...resolved.headers};for(const key of ['range','if-range']){const value=new Headers(options.headers).get(key);if(value)headers[key]=value;}
 return follow(item,secret,await raw(item,secret,{...resolved,method:resolved.method||options.method||'GET',headers},{...options,media:true}),options);
}
async function follow(item,secret,response,options){
 for(let count=0;response.status>=300&&response.status<400;count++){
  if(count>=5){await discardResponse(response);throw Error('미디어 리디렉션이 너무 많습니다.');}
  const location=response.headers.get('location'),previous=response.url||item.url+'/';await discardResponse(response);if(!location)throw Error('미디어 주소를 확인하세요.');const url=new URL(location,previous);if(!allowedMedia(item,url))throw Error('허용되지 않은 미디어 리디렉션입니다.');
  if(url.origin===new URL(item.url).origin){const base=new URL(item.url).pathname.replace(/\/$/,'');if(!url.pathname.startsWith(base+'/'))throw Error('미디어 요청 경로를 확인하세요.');response=await raw(item,secret,{path:url.pathname.slice(base.length),query:Object.fromEntries(url.searchParams),headers:Object.fromEntries(new Headers(options.headers)),method:options.method||'GET'},{...options,media:true});}
  else response=await externalMedia(item,url,options);
 }
 return response;
}
function downloadDescriptor(item,id){
 id=String(id);const encoded=encodeURIComponent(id);
 switch(item.kind){
  case 'plex':return {path:'/library/metadata/'+encoded,resolve:'plex',id};
  case 'kodi':return {path:'/jsonrpc',resolve:'kodi',id:id.replace(/^song:/,'')};
  case 'pcloud':return {path:'/getfilelink',resolve:'pcloud',id};
  case 'jellyfin':case 'emby':return {path:'/Audio/'+encoded+'/stream',query:{static:true}};
  case 'audiobookshelf':{const [itemId,ino]=id.split('::');if(!ino)throw Error('AudioBookshelf 파일 ID를 확인하세요.');return {path:'/api/items/'+encodeURIComponent(itemId),query:{expanded:1},resolve:'audiobookshelf',id};}
  case 'webdav':return {path:id.startsWith('/')?id:'/'+id};
  case 'onedrive':return {path:'/v1.0/me/drive/items/'+encoded+'/content'};
  case 'gdrive':return {path:'/drive/v3/files/'+encoded,query:{alt:'media'}};
  case 'dropbox':return {path:'/2/files/download',method:'POST',headers:{'Dropbox-API-Arg':JSON.stringify({path:id})}};
  case 'box':return {path:'/2.0/files/'+encoded+'/content'};
  default:throw Error('소스 다운로드를 지원하지 않습니다.');
 }
}
module.exports={kinds,sourceURL,descriptor,request,raw,authenticate,media,allowedMedia,downloadDescriptor};
