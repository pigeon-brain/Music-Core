// Network availability and saved configuration are separate startup states.
function failure(error){
 const transport=String(error?.cause?.code||error?.code||'');
 const nodeCodes={ENOTFOUND:'ERR_NAME_NOT_RESOLVED',EAI_AGAIN:'ERR_NAME_NOT_RESOLVED',ECONNREFUSED:'ERR_CONNECTION_REFUSED',ENETUNREACH:'ERR_ADDRESS_UNREACHABLE',EHOSTUNREACH:'ERR_ADDRESS_UNREACHABLE',ETIMEDOUT:'ERR_TIMED_OUT',ECONNRESET:'ERR_CONNECTION_RESET',UND_ERR_CONNECT_TIMEOUT:'ERR_TIMED_OUT',UND_ERR_SOCKET:'ERR_CONNECTION_CLOSED'};
 const code=nodeCodes[transport]||transport.match(/^ERR_[A-Z_]+$/)?.[0]||String(error?.message||'').match(/\bERR_[A-Z_]+\b/)?.[0]||(error?.name==='TimeoutError'?'ERR_TIMED_OUT':undefined);
 const messages={
  ERR_NAME_NOT_RESOLVED:'서버 주소를 찾지 못했습니다. 네트워크나 VPN 연결을 확인하세요.',
  ERR_INTERNET_DISCONNECTED:'네트워크 연결이 끊어져 있습니다.',
  ERR_CONNECTION_REFUSED:'서버가 연결을 받지 않습니다. 서버 실행 상태를 확인하세요.',
  ERR_ADDRESS_UNREACHABLE:'서버에 도달하지 못했습니다. 네트워크나 VPN 연결을 확인하세요.',
  ERR_CONNECTION_TIMED_OUT:'서버 연결 시간이 초과됐습니다.',ERR_TIMED_OUT:'서버 연결 시간이 초과됐습니다.',
  ERR_CONNECTION_CLOSED:'서버 연결이 종료됐습니다.',ERR_CONNECTION_RESET:'서버 연결이 끊어졌습니다.',
  ERR_NETWORK_CHANGED:'네트워크가 변경되어 연결을 다시 시도합니다.',
 };
 if(messages[code])return {message:messages[code],retryable:true};
 if(Number.isInteger(error?.status)&&error.status>=500&&error.status<=599)return {message:'서버가 일시적으로 응답하지 않습니다. 잠시 후 다시 연결하세요.',retryable:true};
 if(code?.startsWith('ERR_CERT_')||code==='ERR_SSL_PROTOCOL_ERROR')return {message:'서버의 HTTPS 인증서를 확인하세요. 인증서 오류로 연결하지 않았습니다.',retryable:false};
 return {message:'저장된 서버에 연결하지 못했습니다. 서버 상태와 저장된 로그인 정보를 확인하세요.',retryable:false};
}

class ConnectionRecovery {
 constructor({connect,showRecovery,retryDelays=[2000,5000,10000,30000]}){
  this.connect=connect;this.showRecovery=showRecovery;this.retryDelays=retryDelays;this.state=null;this.timer=null;this.pending=null;this.closed=false;
 }
 async select(id,automatic=false){
  if(this.closed)return {connected:false};
  if(this.pending){if(this.state?.id===id)return this.pending;throw Error('서버에 연결 중입니다. 현재 연결 시도가 끝난 뒤 전환하세요.');}
  clearTimeout(this.timer);this.timer=null;
  const attempt=automatic?(this.state?.attempt||0)+1:0;
  this.state={id,phase:'connecting',attempt,message:'',retryScheduled:false};
  // Yield before invoking the adapter so a synchronous failure also clears pending.
  this.pending=Promise.resolve().then(async()=>{
   try{await this.connect(id);this.state=null;return {connected:true};}
   catch(error){
    const result=failure(error);const delay=this.retryDelays[attempt];
    const retryScheduled=result.retryable&&delay!==undefined&&!this.closed;
    this.state={id,phase:'failed',attempt,message:result.message,retryScheduled};
    if(!this.closed)await this.showRecovery();
    if(retryScheduled&&!this.closed)this.timer=setTimeout(()=>{this.timer=null;void this.select(id,true).catch(()=>{});},delay);
    return {connected:false};
   }finally{this.pending=null;}
  });
  return this.pending;
 }
 cancelRetry(){clearTimeout(this.timer);this.timer=null;if(this.state)this.state={...this.state,retryScheduled:false};}
 close(){this.closed=true;this.cancelRetry();}
}

async function navigationTimeout(promise,stop,milliseconds=15000){
 let timer;
 try{return await Promise.race([promise,new Promise((_,reject)=>{timer=setTimeout(()=>{const error=Error('ERR_TIMED_OUT');error.code='ERR_TIMED_OUT';reject(error);stop();},milliseconds);})]);}
 finally{clearTimeout(timer);}
}
module.exports={ConnectionRecovery,failure,navigationTimeout};
