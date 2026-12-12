export type SessionEvent={session_id?:string;version?:number;transport_revision?:number;queue_version?:number;output_id?:string;position?:number;outputs_changed?:boolean};
/** fetch streaming supports bearer credentials and the packaged host protocol. */
export async function sessionEvents(token:string,signal:AbortSignal,changed:(event:SessionEvent)=>void,ready:()=>void){
  const response=await fetch('/api/playback/events',{headers:token?{Authorization:`Bearer ${token}`}:{},signal,redirect:'error'});
  if(!response.ok||!response.body||!response.headers.get('content-type')?.startsWith('text/event-stream'))throw Error('변경 알림 연결 실패');
  const reader=response.body.getReader(),decoder=new TextDecoder();let buffer='';
  try{while(!signal.aborted){const value=await reader.read();if(value.done)break;buffer+=decoder.decode(value.value,{stream:true});
    if(buffer.length>65536)throw Error('변경 알림 응답 오류');
    let end;while((end=buffer.indexOf('\n\n'))>=0){const frame=buffer.slice(0,end);buffer=buffer.slice(end+2);
      const event=frame.match(/^event: (.+)$/m)?.[1],data=frame.match(/^data: (.+)$/m)?.[1];
      if(event==='ready')ready();else if(event==='heartbeat')changed({});else if(event==='changed'&&data){try{changed(JSON.parse(data));}catch{}}
    }
  }}finally{await reader.cancel().catch(()=>{});}
}
