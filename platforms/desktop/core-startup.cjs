const {failure}=require('./connection-recovery.cjs');

// A network failure must not prevent the packaged UI from reading verified
// saved originals. Authentication/TLS/configuration errors remain failures.
async function coreStartup(item,secret,destination,{request=require('./connection-http.cjs').request,timeout=5000}={}) {
 try {
  const response=await request(item,secret,destination+'/api/status',{
   headers:secret?{Authorization:'Bearer '+secret}:{},redirect:'error',signal:AbortSignal.timeout(timeout),
  });
  if(!response.ok)throw Object.assign(Error('저장된 서버 연결 실패 ('+response.status+').'),{status:response.status});
  await response.body?.cancel();
  return {online:true};
 }catch(error){
  if(!failure(error).retryable)throw error;
  return {online:false};
 }
}
module.exports={coreStartup};
