const path=require('node:path');const {pathToFileURL}=require('node:url');
const {requestURL}=require('./subsonic-client.cjs');
const sources=require('./source-client.cjs');
const {ArtworkThumbnails,unsupported}=require('./artwork-thumbnails.cjs');
const {ArtworkReadBudget,artworkResponse,busy}=require('./artwork-read-budget.cjs');
const playerURL='music-core://player/index.html';
function install(protocol,net,root,active){
 let thumbnails,thumbnailScope;
 const artworkReads=new ArtworkReadBudget();
 // Electron's native file loader transfers bytes without a Node/Undici body
 // bridge. Resolve IDs against the selected library/account on every request.
 protocol.registerFileProtocol('music-core-file',(request,callback)=>{
  void (async()=>{
   const url=new URL(request.url),current=active();
   if(url.hostname!=='player'||url.pathname!=='/stream'||!current||url.searchParams.get('scope')!==current.item.id||!['GET','HEAD'].includes(request.method))throw Error('Invalid media request');
   const id=url.searchParams.get('id');
   const coreScope=url.searchParams.get('core_scope');
   const file=coreScope&&['core','local'].includes(current.item.kind)&&coreScope===current.coreMedia?.scope({...current.item,url:current.origin},current.secret)
     ?await current.coreMedia.verifiedFile(coreScope,url.searchParams.get('revision'))
     :current.item.kind==='files'?await current.files.file(current.item,id):(current.item.kind==='subsonic'||sources.kinds.has(current.item.kind))&&url.searchParams.get('offline')==='1'?current.media.file(current.item.id,id):null;
   if(!file)throw Error('Unavailable media');
   const headers=new Headers(request.headers);headers.delete('if-range');
   const descriptor=await require('./file-stream.cjs').fileResponse(file,new Request(url,{method:'HEAD',headers}));
   if(descriptor.status===416){callback({error:-328});return;}
   descriptor.headers.delete('etag');
   callback({path:file,statusCode:descriptor.status,headers:Object.fromEntries(descriptor.headers)});
  })().catch(()=>callback({error:-6}));
 });
 const localRedirect=(current,url)=>{const target=new URL('music-core-file://player/stream');target.search=url.search;target.searchParams.set('scope',current.item.id);return Response.redirect(target.href,307);};
 protocol.handle('music-core',async request=>{
  const url=new URL(request.url);if(url.hostname!=='player')return new Response(null,{status:404});
  if(url.pathname==='/bootstrap.html')return new Response('<!doctype html><html lang="ko"><meta charset="utf-8"><title>Music Core</title></html>',{headers:{'Content-Type':'text/html; charset=utf-8','Content-Security-Policy':"default-src 'none'"}});
  const current=active();
  // Folder admission belongs to the native chooser. The API proxy injects
  // the local owner token, so it must never forward this route from a renderer.
  if(current?.item.kind==='local'){
   let localPath;try{localPath=decodeURIComponent(url.pathname);}catch{return new Response(null,{status:400});}
   if(localPath==='/api/desktop/allow-folder')return Response.json({detail:'앱의 폴더 선택을 사용하세요.'},{status:403});
  }
  if(url.pathname==='/subsonic-stream'&&url.searchParams.get('offline')==='1'&&current&&sources.kinds.has(current.item.kind)&&['GET','HEAD'].includes(request.method))return localRedirect(current,url);
  if(url.pathname==='/source-media'){
   if(!current||!sources.kinds.has(current.item.kind)||!['GET','HEAD'].includes(request.method))return new Response(null,{status:401});
   const original=url.searchParams.get('size')==='0';
   try{
    if((url.searchParams.get('spec')||'').length>16384)throw Error('Invalid descriptor');
    const spec=JSON.parse(url.searchParams.get('spec')),headers=new Headers();for(const key of ['range','if-range'])if(request.headers.has(key))headers.set(key,request.headers.get(key));
    const response=await sources.media(current.item,current.secret,spec,{headers,method:request.method,signal:request.signal,fetcher:net.fetch.bind(net),...(original?{cache:'no-store'}:{})});
    if(!original)return response;
    const responseHeaders=new Headers(response.headers);responseHeaders.set('Cache-Control','no-store');responseHeaders.delete('etag');responseHeaders.delete('last-modified');
    return new Response(response.body,{status:response.status,statusText:response.statusText,headers:responseHeaders});
   }catch{return new Response(null,{status:502,...(original?{headers:{'Cache-Control':'no-store'}}:{})});}
  }
  if(url.pathname.startsWith('/api/')||url.pathname==='/subsonic-stream'){
   if(!current)return Response.json({detail:'음악 서버를 선택하세요.'},{status:401});
   const headers=new Headers(request.headers);headers.delete('origin');headers.delete('host');headers.delete('authorization');
   let destination;
   const original=/^\/api\/assets\/[^/]+\/artwork$/.test(url.pathname)&&url.searchParams.get('size')==='0';
   if(original){headers.set('Cache-Control','no-store');headers.set('Pragma','no-cache');}
   if(current.item.kind==='files'){
    const noStore=original?{'Cache-Control':'no-store'}:{};
    let release;
    try {
     if(url.pathname==='/subsonic-stream')return localRedirect(current,url);
     const match=/^\/api\/assets\/([^/]+)\/artwork$/.exec(url.pathname);if(!match)return new Response(null,{status:404});
     if(!['GET','HEAD'].includes(request.method))return new Response(null,{status:405,headers:{...noStore,Allow:'GET, HEAD'}});
     const id=decodeURIComponent(match[1]);
     const stillActive=()=>{
      const selected=active();
      return selected?.item?.kind==='files'&&selected.item.id===current.item.id&&
       selected.item.url===current.item.url&&selected.files===current.files;
     };
     release=await artworkReads.acquire(request.signal);
     request.signal.throwIfAborted();
     if(!stillActive())return new Response(null,{status:404,headers:noStore});
     const scope=JSON.stringify([current.item.id,current.item.url]);
     if(thumbnailScope!==scope){thumbnails?.clear();thumbnails=new ArtworkThumbnails(current.nativeImage);thumbnailScope=scope;}
     const size=original?0:Number(url.searchParams.get('size'))>384?960:384;
     const image=await thumbnails.select(current.files.artworkCandidates(current.item,id,request.signal),size,request.signal);
     if(!image||!stillActive())return new Response(null,{status:404,headers:noStore});
     const response=artworkResponse(image,original?'no-store':'private, no-cache',request.signal,stillActive,release,request.method==='HEAD');
     release=null;
     return response;
    }catch(error){return new Response(null,{status:error?.code===unsupported?415:error?.code===busy?503:404,headers:noStore});}
    finally{release?.();}
   }else if(current.item.kind==='subsonic'){
    const match=/^\/api\/assets\/([^/]+)\/artwork$/.exec(url.pathname);
    if(match)destination=requestURL(current.item,current.secret,'getCoverArt',{id:decodeURIComponent(match[1]),...(!original?{size:url.searchParams.get('size')||384}:{})});
    else if(url.pathname==='/subsonic-stream'){
     if(url.searchParams.get('offline')==='1')return localRedirect(current,url);
     destination=requestURL(current.item,current.secret,url.searchParams.get('download')==='1'?'download':'stream',Object.fromEntries([...url.searchParams].filter(([k])=>['id','maxBitRate','format','timeOffset'].includes(k))));
    }
    else return Response.json({detail:'이 서버에서는 Core 전용 요청을 지원하지 않습니다.'},{status:404});
   }else{
    destination=current.origin+url.pathname+url.search;
    if(current.secret)headers.set('Authorization','Bearer '+current.secret);
   }
   const method=request.method;
   // Chromium's network service keeps streamed audio out of the Node/Undici
   // heap. Range and cancellation remain attached to the media request.
   const response=await require('./connection-http.cjs').request(current.item,current.secret,destination,{method,headers,redirect:'error',signal:request.signal,...(original?{cache:'no-store'}:{}),
    ...(!['GET','HEAD'].includes(method)?{body:await request.arrayBuffer()}:{} )},net.fetch.bind(net));
   if(!original)return response;
   const responseHeaders=new Headers(response.headers);responseHeaders.set('Cache-Control','no-store');responseHeaders.delete('etag');responseHeaders.delete('last-modified');
   return new Response(response.body,{status:response.status,statusText:response.statusText,headers:responseHeaders});
  }
  let decoded;try{decoded=decodeURIComponent(url.pathname);}catch{return new Response(null,{status:400});}
  const file=path.resolve(root,'.'+(decoded==='/'?'/index.html':decoded));
  if(!file.startsWith(path.resolve(root)+path.sep))return new Response(null,{status:403});
  return net.fetch(pathToFileURL(file).href);
 });
}
module.exports={install,playerURL};
