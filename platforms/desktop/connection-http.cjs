const https=require('node:https'),{Readable}=require('node:stream');
const forbidden=new Set(['host','connection','content-length','transfer-encoding','upgrade','cookie','proxy-authorization','accept-encoding','range']);
function options(input={}){
 const headers={};if(!Array.isArray(input.headers||[])||(input.headers||[]).length>20)throw Error('사용자 정의 헤더는 최대 20개입니다.');
 for(const row of input.headers||[]){const name=String(row.name||'').trim(),value=String(row.value||'');const key=name.toLowerCase();
  if(!/^[!#$%&'*+.^_`|~0-9A-Za-z-]+$/.test(name)||forbidden.has(key)||key.startsWith('sec-')||/[\r\n\0]/.test(value)||value.length>4096||headers[key]!==undefined)throw Error('헤더 이름·값 또는 중복을 확인하세요.');headers[key]=value;
 }
 const basic=input.basic||{};if(String(basic.username||'').length>1024||String(basic.password||'').length>4096)throw Error('HTTP 기본 인증 계정 길이를 확인하세요.');
 if(basic.enabled&&(!basic.sameCredentials&&(!basic.username||basic.password===undefined)||String(basic.username||'').includes(':')||/[\r\n\0]/.test(String(basic.username||''))))throw Error('HTTP 기본 인증 계정을 확인하세요.');
 if(basic.enabled&&headers.authorization!==undefined)throw Error('Authorization 헤더와 HTTP 기본 인증을 동시에 설정할 수 없습니다.');
 return {legacy:!!input.legacy,headers:Object.entries(headers).map(([name,value])=>({name,value})),basic:{enabled:!!basic.enabled,sameCredentials:basic.sameCredentials!==false,username:String(basic.username||''),password:String(basic.password||'')},...(input.certificate?{certificate:input.certificate}:{})};
}
function requestHeaders(item,secret,incoming){
 const out=new Headers(incoming);const config=item.transport||{};
 for(const row of config.headers||[])out.set(row.name,row.value);
 if(config.basic?.enabled){const b=config.basic;const username=b.sameCredentials?item.username:b.username,password=b.sameCredentials?secret:b.password;
  if(!username||String(username).includes(':'))throw Error('HTTP 기본 인증 사용자 이름을 확인하세요.');out.set('Authorization','Basic '+Buffer.from(username+':'+password,'utf8').toString('base64'));}
 return out;
}
// Ordinary playback remains in Chromium. Only PKCS#12 needs Node's TLS adapter;
// its body is streamed with backpressure, never materialized as a full audio file.
function request(item,secret,url,init={},fetcher=global.fetch){
 url=new URL(url);const base=new URL(item.url||url.origin);
 if(url.origin!==base.origin)throw Error('연결된 서버 밖으로 인증 정보를 전송할 수 없습니다.');
 const headers=requestHeaders(item,secret,init.headers),certificate=item.transport?.certificate;
 if(!certificate)return fetcher(url,{...init,headers,redirect:init.redirect==='manual'?'manual':'error'});
 if(url.protocol!=='https:')throw Error('클라이언트 인증서는 HTTPS 서버에서 사용하세요.');
 return new Promise((resolve,reject)=>{
  let req;try{req=https.request(url,{method:init.method||'GET',headers:Object.fromEntries(headers),pfx:Buffer.from(certificate.pfx,'base64'),passphrase:certificate.password,signal:init.signal},res=>{
   if(res.statusCode>=300&&res.statusCode<400&&init.redirect!=='manual'){res.destroy();reject(Error('인증 정보를 보호하기 위해 서버 리디렉션을 허용하지 않습니다.'));return;}
   const responseHeaders=new Headers();for(let i=0;i<res.rawHeaders.length;i+=2)responseHeaders.append(res.rawHeaders[i],res.rawHeaders[i+1]);
   resolve(new Response(['HEAD'].includes(init.method)||[204,205,304].includes(res.statusCode)?null:Readable.toWeb(res),{status:res.statusCode,headers:responseHeaders}));
  });}catch{reject(Error('클라이언트 인증서 형식이나 암호를 확인하세요.'));return;}
  req.on('error',error=>reject(Object.assign(Error('서버 TLS 연결 실패 ('+String(error.code||'TLS_ERROR')+').'),{code:error.code})));req.end(init.body?Buffer.from(init.body):undefined);
 });
}
module.exports={options,requestHeaders,request};
