module.exports={type:'object',required:['items','activeId'],properties:{
 items:{type:'array',items:{type:'object',required:['id','name','url','kind'],properties:{
  id:{type:'string',minLength:1},name:{type:'string',minLength:1,maxLength:100},
  url:{type:'string'},kind:{enum:['core','local','subsonic','files']},transportSecret:{type:'string'},secret:{type:'string'},username:{type:'string'},auth:{enum:['password','apiKey']}
 }}},activeId:{type:['string','null']}
}};
