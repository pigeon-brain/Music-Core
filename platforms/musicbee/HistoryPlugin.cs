// MusicBee public API interop; upstream declarations and read flow are recorded
// in docs/reference-review.ko.md. This adapter never changes MusicBee records.
using System;
using System.Globalization;
using System.IO;
using System.IO.Pipes;
using System.Runtime.InteropServices;
using System.Security.AccessControl;
using System.Security.Principal;
using System.Text;
using System.Threading;

namespace MusicBeePlugin {
 public class Plugin {
  public enum PluginType { General=1 }
  public enum ReceiveNotificationFlags { StartupOnly=0 }
  public enum NotificationType { PluginStartup=0 }
  public enum PluginCloseReason { MusicBeeClosing=1,UserDisabled=2,StopNoUnload=3 }
  [StructLayout(LayoutKind.Sequential)] public class PluginInfo {
   public short PluginInfoVersion=1; public PluginType Type=PluginType.General;
   public string Name="Music Core History",Description="Read ratings, favorites and play counts on request",Author="Music Core",TargetApplication="Music Core";
   public short VersionMajor=1,VersionMinor=1,Revision=0,MinInterfaceVersion=41,MinApiRevision=53;
   public ReceiveNotificationFlags ReceiveNotifications=ReceiveNotificationFlags.StartupOnly;public int ConfigurationPanelHeight=0;
  }
  delegate string GetField(string file,int field);
  delegate bool Query(string query);
  delegate string NextFile();
  Delegate property,tag,query,next;Type propertyKind,tagKind;volatile bool stopped;NamedPipeServerStream pipe;
  static void Diagnostic(string stage){try{var file=Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.ApplicationData),"MusicBee","MusicCoreHistory-status.txt");if(File.Exists(file)&&new FileInfo(file).Length>8192)File.WriteAllText(file,"");File.AppendAllText(file,stage+"\n");}catch{}}
  public PluginInfo Initialise(IntPtr api){
   Diagnostic("initialising");
   try{
    if(Marshal.ReadInt16(api,2)<53){Diagnostic("unsupported-api");return new PluginInfo();}
    // CLR can return the host's original managed delegate for its function
    // pointer. Retain it instead of casting it to this assembly's delegate type.
    property=Marshal.GetDelegateForFunctionPointer(Marshal.ReadIntPtr(api,4+6*IntPtr.Size),typeof(GetField));
    tag=Marshal.GetDelegateForFunctionPointer(Marshal.ReadIntPtr(api,4+7*IntPtr.Size),typeof(GetField));
    query=Marshal.GetDelegateForFunctionPointer(Marshal.ReadIntPtr(api,4+12*IntPtr.Size),typeof(Query));
    next=Marshal.GetDelegateForFunctionPointer(Marshal.ReadIntPtr(api,4+13*IntPtr.Size),typeof(NextFile));
    propertyKind=property.GetType().GetMethod("Invoke").GetParameters()[1].ParameterType;
    tagKind=tag.GetType().GetMethod("Invoke").GetParameters()[1].ParameterType;
    Diagnostic("ready");
   }catch(Exception ex){stopped=true;Diagnostic("initialise: "+ex.GetType().Name);}
   return new PluginInfo();
  }
  public void ReceiveNotification(string file,NotificationType type){if(type==NotificationType.PluginStartup&&!stopped&&property!=null){Diagnostic("starting-reader");var worker=new Thread(Serve);worker.IsBackground=true;worker.Start();}}
  public bool Configure(IntPtr panel){return false;}public void SaveSettings(){}public void Uninstall(){}
  public void Close(PluginCloseReason reason){stopped=true;try{if(pipe!=null)pipe.Dispose();}catch{}}
  void Serve(){
   while(!stopped){
    try{
     var security=new PipeSecurity();security.SetAccessRuleProtection(true,false);
     security.AddAccessRule(new PipeAccessRule(WindowsIdentity.GetCurrent().User,PipeAccessRights.FullControl,AccessControlType.Allow));
     security.AddAccessRule(new PipeAccessRule(new SecurityIdentifier(WellKnownSidType.NetworkSid,null),PipeAccessRights.FullControl,AccessControlType.Deny));
     using(pipe=new NamedPipeServerStream("music-core-history-v2",PipeDirection.InOut,1,PipeTransmissionMode.Byte,PipeOptions.Asynchronous,4096,4096,security)){
      Diagnostic("waiting-for-request");pipe.WaitForConnection();if(stopped)break;
      using(var reader=new StreamReader(pipe,Encoding.UTF8,false,4096,true)){
       // A connected idle client must not occupy the single read endpoint forever.
       var request=reader.ReadLineAsync();if(!request.Wait(5000)){Diagnostic("request-timeout");continue;}if(request.Result!="snapshot"){Diagnostic("request-invalid-length: "+(request.Result==null?-1:request.Result.Length));continue;}
       string snapshot=null;
       Diagnostic("reading-snapshot");try{snapshot=Snapshot();Diagnostic("snapshot-length: "+snapshot.Length);}catch(Exception ex){Diagnostic("snapshot: "+ex.GetType().Name+"/"+(ex.InnerException==null?"":ex.InnerException.GetType().Name));snapshot="";}
       byte[] data=Encoding.UTF8.GetBytes(snapshot??"");if(data.Length>16*1024*1024)data=new byte[0];
       var current=pipe;using(var timeout=new System.Threading.Timer(_=>{try{current.Dispose();}catch{}},null,30000,Timeout.Infinite)){
        byte[] length=Encoding.ASCII.GetBytes(data.Length.ToString(CultureInfo.InvariantCulture)+"\n");
        pipe.Write(length,0,length.Length);pipe.Write(data,0,data.Length);pipe.Flush();pipe.WaitForPipeDrain();
       }
      }
     }
    }catch(Exception ex){Diagnostic("reader: "+ex.GetType().Name);if(!stopped)Thread.Sleep(500);}
   }
  }
  static string Cell(string text){return "\""+(text??"").Replace("\"","\"\"")+"\"";}
  static string Field(Delegate fn,Type kind,string file,int value){return (string)fn.DynamicInvoke(file,kind.IsEnum?Enum.ToObject(kind,value):(object)value);}
  string Snapshot(){
   var result=new StringBuilder("File Path,Title,Love,Rating,Play Count,Last Played\n");
   if(!(bool)query.DynamicInvoke(new object[]{null}))return result.ToString();
   int count=0;string file;
   while(!stopped&&!string.IsNullOrEmpty(file=(string)next.DynamicInvoke())){
    if(++count>50000)throw new InvalidOperationException();
    string love=Field(tag,tagKind,file,76),rating=Field(tag,tagKind,file,75),last=Field(property,propertyKind,file,13);double score;DateTime played;
    bool liked=love=="L"||love=="lfm"||love=="Llfm"||love=="1"||string.Equals(love,"true",StringComparison.OrdinalIgnoreCase)||string.Equals(love,"Loved",StringComparison.OrdinalIgnoreCase);
    if(double.TryParse(rating,NumberStyles.Float,CultureInfo.CurrentCulture,out score))rating=score.ToString(CultureInfo.InvariantCulture);
    if(DateTime.TryParse(last,CultureInfo.CurrentCulture,DateTimeStyles.AssumeLocal,out played))last=played.ToUniversalTime().ToString("o");else last="";
    result.Append(Cell(file)).Append(',').Append(Cell(Field(tag,tagKind,file,65))).Append(',').Append(liked?"true":"false").Append(',').Append(Cell(rating)).Append(',').Append(Cell(Field(property,propertyKind,file,14))).Append(',').Append(Cell(last)).Append('\n');
    if(result.Length>16*1024*1024)throw new InvalidOperationException();
   }
   return result.ToString();
  }
 }
}
