module.exports={type:'object',required:['items','activeId'],properties:{
 items:{type:'array',items:{type:'object',required:['id','name','url','kind'],properties:{
  id:{type:'string',minLength:1},name:{type:'string',minLength:1,maxLength:100},
  url:{type:'string'},kind:{enum:['core','local','subsonic','files','plex','emby','jellyfin','audiobookshelf','kodi','webdav','onedrive','gdrive','dropbox','box','pcloud']},transportSecret:{type:'string'},secret:{type:'string'},username:{type:'string'},auth:{enum:['password','apiKey','token']},source:{type:'object',additionalProperties:false,properties:{userId:{type:'string',maxLength:1024},libraryId:{type:'string',maxLength:1024},rootPath:{type:'string',maxLength:4096},region:{enum:['us','eu']}}}
 }}},activeId:{type:['string','null']}
}};
