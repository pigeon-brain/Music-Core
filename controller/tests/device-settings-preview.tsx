// Development-only Android bridge fixture. Never included in the production entry.
const params=new URLSearchParams(location.search);
const qa={permission:false,registered:false,failCapabilities:params.has('fail'),failLoad:params.has('load-error'),failSave:false,quality:params.get('quality')||'converted',actions:[] as string[],version:1,
  preferences:{mode:'auto',network_mode:'auto',metered_kbps:192,unmetered_kbps:0,bluetooth_kbps:256,custom_kbps:192}};
(window as any).deviceSettingsQA=qa;
const status=()=>({permission:qa.permission,devices:qa.permission?[{address:'00:11:22:33:44:55',name:'검사용 이어폰',registered:qa.registered}]:[],message:qa.permission?'기기 정보를 조회할 수 있습니다.':'근처 기기 권한을 허용하세요.'});
window.MusicCoreNativeBridge={onmessage:null,postMessage(raw){
  const {id,action,body}=JSON.parse(raw);qa.actions.push(action);
  void (async()=>{
    let result:unknown={};
    try{
      if(action==='capabilities'){
        if(qa.failCapabilities){qa.failCapabilities=false;throw new Error('검사용 연결 실패');}
        result={bluetooth_details:!params.has('unsupported')};
      }else if(action==='bluetooth-status')result=status();
      else if(action==='bluetooth-permission'){qa.permission=true;result=status();}
      else if(action==='bluetooth-associate'){qa.registered=true;result=status();}
      else if(action==='bluetooth-forget'){qa.registered=false;result=status();}
      else if(action==='hello')result={clientId:'00000000-0000-4000-8000-000000000999',sessionId:''};
      else if(action==='offline')result={plans:[],used_bytes:0,max_bytes:2147483648,wifi_only:true,downloads_paused:false,system_resume_enabled:true,cached_tracks:0,outbox:[]};
      else if(action==='api'){
        if(params.has('offline'))throw new Error('검사용 서버 연결 실패');
        if(body.path.startsWith('/stream-settings/')){
          if(body.method==='GET'&&qa.failLoad){qa.failLoad=false;throw new Error('검사용 설정 로드 실패');}
          if(body.method==='PUT'){
            if(qa.failSave){qa.failSave=false;throw new Error('검사용 저장 실패');}
            if(body.body.expected_version!==qa.version)throw Object.assign(new Error('설정 충돌'),{status:409});
            qa.preferences=body.body.preferences;qa.version++;
          }
          result={version:qa.version,preferences:qa.preferences};
        }else result=await (await window.fetch('/api'+body.path,{method:body.method,body:body.body?JSON.stringify(body.body):undefined})).json();
        if((result as any)?.output){
          (result as any).output={id:'00000000-0000-4000-8000-000000000999',label:'Android · 테스트',connected:true,generation:1,quality:qa.quality==='empty'?undefined:{version:1,preferences:qa.preferences,
            context:{network:'unmetered',platform:'android',route:'bluetooth',device_name:'검사용 Bluetooth 이어폰',route_verified:true,pcm_sample_rate:params.has('desktop')?undefined:48000,pcm_encoding:params.has('desktop')?undefined:'PCM 16bit',os_sample_rate:params.has('desktop')?48000:undefined,os_encoding:params.has('desktop')?'PCM 24bit':undefined,os_channels:params.has('desktop')?2:undefined,os_format_source:params.has('desktop')?'WASAPI device format':undefined,max_sample_rate:48000,bluetooth_status:'OS에서 코덱 구성을 공개하지 않습니다.'},
            stream:{mode:'auto',source:{codec:'flac',sample_rate:96000,bit_depth:24,kbps:2850},profile:qa.quality==='original'?null:qa.quality==='resample'?{codec:'flac',sample_rate:48000,bit_depth:24}:{codec:'mp3',sample_rate:48000,kbps:256},lossy:qa.quality==='converted',limit_kbps:256,reasons:['Bluetooth 전송 상한 256 kbps'],start:0}}};
        }
      }
      this.onmessage?.({data:JSON.stringify({id,result})});
    }catch(error){this.onmessage?.({data:JSON.stringify({id,error:(error as Error).message,status:(error as {status?:number}).status})});}
  })();
}};
await import('./navigation-preview');
export {};
