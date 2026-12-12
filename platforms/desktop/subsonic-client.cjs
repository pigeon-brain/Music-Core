const crypto=require('node:crypto');
const {readBoundedText,discardResponse}=require('./bounded-response.cjs');
const endpoints=new Set(['ping','getMusicFolders','getIndexes','getMusicDirectory','getArtists','getArtist','getAlbumList2','getAlbum','getSong','search3','getGenres','getSongsByGenre','getPlaylists','getPlaylist','createPlaylist','updatePlaylist','deletePlaylist','getRandomSongs','getStarred2','star','unstar','setRating','scrobble','getLyricsBySongId','getOpenSubsonicExtensions','getScanStatus','stream','download','getCoverArt']);
function serverURL(value){
 let url;try{url=new URL(String(value).trim());}catch{throw Error('서버 주소를 확인하세요.');}
 if(!['https:','http:'].includes(url.protocol)||url.username||url.password||url.search||url.hash)throw Error('HTTP 또는 HTTPS 서버 주소를 입력하세요.');
 return url.href.replace(/\/$/,'');
}
function requestURL(item,secret,endpoint,params={}){
 if(!endpoints.has(endpoint))throw Error('지원하지 않는 OpenSubsonic 요청입니다.');
 const url=new URL(serverURL(item.url)+'/rest/'+endpoint+'.view');
 url.search=new URLSearchParams({v:'1.16.1',c:'MusicCore',f:'json'}).toString();
 for(const [key,value] of Object.entries(params)){
  if(['u','p','t','s','apiKey','v','c','f'].includes(key)||value==null)continue;
  for(const entry of Array.isArray(value)?value:[value])url.searchParams.append(key,String(entry));
 }
 if(item.auth==='apiKey')url.searchParams.set('apiKey',secret);
 else if(item.transport?.legacy){url.searchParams.set('u',item.username);url.searchParams.set('p','enc:'+Buffer.from(secret,'utf8').toString('hex'));}
 else {const salt=crypto.randomBytes(16).toString('hex');url.searchParams.set('u',item.username);url.searchParams.set('s',salt);url.searchParams.set('t',crypto.createHash('md5').update(secret+salt).digest('hex'));}
 return url;
}
async function jsonRequest(item,secret,endpoint,params,timeout=15000){
 const response=await require('./connection-http.cjs').request(item,secret,requestURL(item,secret,endpoint,params),{redirect:'error',signal:AbortSignal.timeout(timeout)});
 if(!response.ok){await discardResponse(response);throw Object.assign(Error('음악 서버 요청 실패 ('+response.status+').'),{status:response.status});}
 const text=await readBoundedText(response);
 let data;try{data=JSON.parse(text)['subsonic-response'];}catch{throw Error('OpenSubsonic 서버 응답이 올바르지 않습니다.');}
 if(data?.status!=='ok'){
  const code=data?.error?.code;
  const status=code===50?403:[40,41,42,43,44].includes(code)?401:400;
  throw Object.assign(Error(String(data?.error?.message||'음악 서버 인증·요청 실패').slice(0,500)),{status});
 }
 return {data,total:response.headers.get('x-total-count')?Number(response.headers.get('x-total-count')):null};
}
module.exports={serverURL,requestURL,jsonRequest};
