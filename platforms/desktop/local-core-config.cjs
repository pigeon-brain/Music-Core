const fs=require('node:fs'),path=require('node:path');
function options(environment=process.env,directory=__dirname){
 let bundled;try{bundled=JSON.parse(fs.readFileSync(path.join(directory,'core-runtime.json'),'utf8'));}catch(error){if(error.code!=='ENOENT')throw Error('내장 음악 엔진 설정을 확인하세요.');}
 if(bundled&&bundled.runtime!=='go')throw Error('지원하지 않는 내장 음악 엔진 설정입니다.');
 const runtime=environment.MUSIC_DESKTOP_CORE_RUNTIME||bundled?.runtime||'python';
 if(!['go','python'].includes(runtime))throw Error('로컬 음악 엔진 설정을 확인하세요.');
 return runtime==='go'?{runtime:'go',executable:environment.MUSIC_DESKTOP_GO_BINARY,databaseURL:environment.MUSIC_DESKTOP_DATABASE_URL,ffmpeg:environment.MUSIC_DESKTOP_FFMPEG}:{};
}
module.exports={options};
