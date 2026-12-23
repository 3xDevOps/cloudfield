// One static program, both ends of the command split.
//   rx ORIGPATH ARGV0 ARGS...  binfmt_misc interpreter (flags POF): the stub, in the agent VM
//   rx --serve                 PID 1 of the work VM, on vsock port 7000
//   rx --agent PROGRAM ARGS... PID 1 of the agent VM: starts the agent once, then sends every program start away
// Throwaway proof code; it is never merged.
#define _GNU_SOURCE
#include <arpa/inet.h>
#include <errno.h>
#include <fcntl.h>
#include <grp.h>
#include <netinet/in.h>
#include <linux/vm_sockets.h>
#include <poll.h>
#include <signal.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/auxv.h>
#include <sys/ioctl.h>
#include <sys/ptrace.h>
#include <sys/resource.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/syscall.h>
#include <sys/wait.h>
#include <termios.h>
#include <time.h>
#include <unistd.h>
#define CREDIT 65536
#define RETRY_SECS 60    // how long a new command waits for a live work VM
#define LOST "The machine that runs commands was lost while this command was running. It may have partly finished."
struct hdr{uint32_t uid,gid,umask;uint8_t tty[3],same12,shut[3];struct winsize ws;struct termios tio;uint64_t ign;uint32_t slen,argc,envc;};
static int wall(int fd,const void*b,size_t n){const char*p=b;while(n){ssize_t k=write(fd,p,n);if(k<0){if(errno==EINTR)continue;if(errno==EAGAIN){struct pollfd q={fd,POLLOUT,0};poll(&q,1,-1);continue;}return -1;}p+=k;n-=k;}return 0;}
static int rall(int fd,void*b,size_t n){char*p=b;while(n){ssize_t k=read(fd,p,n);if(k<0&&errno==EINTR)continue;if(k<=0)return -1;p+=k;n-=k;}return 0;}
static int frame(int s,char t,const void*b,uint32_t n){char h[5+65536];h[0]=t;memcpy(h+1,&n,4);if(n)memcpy(h+5,b,n);return wall(s,h,n+5);}
static int rframe(int s,char*t,char*b,uint32_t*n){char h[5];if(rall(s,h,5))return -1;*t=h[0];memcpy(n,h+1,4);if(*n>65536)return -1;return *n?rall(s,b,*n):0;}
static long mono(void){struct timespec t;clock_gettime(CLOCK_MONOTONIC,&t);return t.tv_sec;}
static int dial(unsigned port){int s=socket(AF_VSOCK,SOCK_STREAM|SOCK_CLOEXEC,0);struct sockaddr_vm a={.svm_family=AF_VSOCK,.svm_cid=VMADDR_CID_HOST,.svm_port=port};if(connect(s,(void*)&a,sizeof a)){close(s);return -1;}return s;}
static void bootid(char id[37]){int f=open("/proc/sys/kernel/random/boot_id",O_RDONLY|O_CLOEXEC);if(rall(f,id,36))_exit(1);id[36]=0;close(f);}

/* ---------- stub ---------- */
static int S;static sigset_t allsig;
static void onsig(int g){int e=errno;if(g==SIGWINCH){struct winsize w;for(int i=0;i<3;i++)if(!ioctl(i,TIOCGWINSZ,&w)){frame(S,'W',&w,sizeof w);break;}}else{int32_t v=g;frame(S,'S',&v,4);}errno=e;}
static struct termios saved;static int rawfd=-1;
static void untty(void){if(rawfd>=0)tcsetattr(rawfd,TCSADRAIN,&saved);}
static int lost(const char*m){untty();dprintf(2,"\r\n%s\r\n",m);_exit(255);}
static int stub(int c,char**v,char**env){
  if(c<3)return 127;
  char*path=v[1];char**av=v+2;static char rp[4097];if(!strncmp(path,"/proc/",6)){char fp[40];snprintf(fp,40,"/proc/self/fd/%lu",getauxval(AT_EXECFD));int k=readlink(fp,rp,4096);if(k>0&&rp[0]=='/')path=rp;}
  close(getauxval(AT_EXECFD)?getauxval(AT_EXECFD):-1); // Codex starts its sandbox helper as /proc/self/fd/3
  int ac=c-2;long t0=mono();
  char hi;
  // The work side speaks first. Until it has, nothing was sent, so dialling again cannot run a command twice.
  while((S=dial(7000))<0||rall(S,&hi,1)){if(S>=0)close(S);if(mono()-t0>=RETRY_SECS)lost("The machine that runs commands is not available. This command was NOT started.");usleep(50000);}
  struct hdr h={.uid=getuid(),.gid=getgid()};h.umask=umask(0);umask(h.umask);
  struct stat a,b;for(int i=0;i<3;i++){h.tty[i]=isatty(i);h.shut[i]=fcntl(i,F_GETFD)<0;if(h.tty[i]){ioctl(i,TIOCGWINSZ,&h.ws);tcgetattr(i,&h.tio);if(rawfd<0)rawfd=i;}}
  h.same12=!fstat(1,&a)&&!fstat(2,&b)&&a.st_dev==b.st_dev&&a.st_ino==b.st_ino;
  for(int g=1;g<32;g++){struct sigaction o;if(!sigaction(g,0,&o)&&o.sa_handler==SIG_IGN)h.ign|=1ull<<g;}
  signal(SIGPIPE,SIG_IGN); // the write of the request must report a dead peer, not kill the stub
  char cwd[4096];if(!getcwd(cwd,sizeof cwd))strcpy(cwd,"/");
  size_t n=strlen(path)+strlen(cwd)+2;for(int i=0;i<ac;i++)n+=strlen(av[i])+1;int ec=0;for(;env[ec];ec++)n+=strlen(env[ec])+1;
  char*buf=malloc(n),*p=buf;p=stpcpy(p,path)+1;p=stpcpy(p,cwd)+1;for(int i=0;i<ac;i++)p=stpcpy(p,av[i])+1;for(int i=0;i<ec;i++)p=stpcpy(p,env[i])+1;
  h.slen=n;h.argc=ac;h.envc=ec;char k='X';if(wall(S,&k,1)||wall(S,&h,sizeof h)||wall(S,buf,n))lost(LOST);free(buf);
  sigfillset(&allsig);sigset_t none;sigemptyset(&none);
  struct sigaction sa={.sa_handler=onsig,.sa_flags=SA_RESTART,.sa_mask=allsig};for(int g=1;g<32;g++)if(g!=SIGKILL&&g!=SIGSTOP&&g!=SIGCHLD&&g!=SIGPIPE&&g!=SIGTTOU&&g!=SIGTTIN&&g!=SIGSEGV&&g!=SIGBUS)sigaction(g,&sa,0);
  signal(SIGTTOU,SIG_IGN);sigprocmask(SIG_SETMASK,&none,0);
  if(rawfd>=0){saved=h.tio;struct termios r=saved;cfmakeraw(&r);tcsetattr(rawfd,TCSADRAIN,&r);}
  int in=!h.shut[0],credit=CREDIT,done=0;static char d[65536];char t;uint32_t l;
  for(;;){struct pollfd q[2]={{S,POLLIN,0},{in&&credit>0&&!done?0:-1,POLLIN,0}};int r=poll(q,2,-1);
    if(r<0)continue;
    if(q[0].revents){if(rframe(S,&t,d,&l)){if(done)_exit(0);lost(LOST);}
      if(t=='1'||t=='2'){if(wall(t-'0',d,l)){char w=t;frame(S,'c',&w,1);close(t-'0');}} // reader went away: tell the far side so the program gets SIGPIPE
      else if(t=='k'){int32_t x;memcpy(&x,d,4);credit+=x;}
      else if(t=='c')close(d[0]-'0');
      else if(t=='i'){in=0;close(0);}
      else if(t=='g')_exit(0);
      else if(t=='x'){int32_t st;memcpy(&st,d,4);untty();rawfd=-1;done=1;
        if(l>4&&d[4]==1){ // group still has members: leave a shadow process in this pid's group, then exit like the real one
          sigprocmask(SIG_SETMASK,&allsig,0);if(fork()==0){in=0;sigprocmask(SIG_SETMASK,&none,0);continue;}}
        if(WIFSIGNALED(st)){int g=WTERMSIG(st);struct rlimit z={0,0};setrlimit(RLIMIT_CORE,&z);signal(g,SIG_DFL);sigset_t u;sigemptyset(&u);sigprocmask(SIG_SETMASK,&u,0);kill(getpid(),g);pause();}
        _exit(WEXITSTATUS(st));}
    }
    if(q[1].revents&&!q[0].revents){int m=credit<16384?credit:16384;ssize_t k=read(0,d,m);if(k>0){credit-=k;sigset_t o;sigprocmask(SIG_SETMASK,&allsig,&o);frame(S,'0',d,k);sigprocmask(SIG_SETMASK,&o,0);}else if(k==0||errno!=EINTR){in=0;frame(S,'e',0,0);}}
  }}

/* ---------- work side ---------- */
static void run_exec(int s){
  struct hdr h;if(rall(s,&h,sizeof h)||h.slen>8<<20)_exit(1);char*b=malloc(h.slen+1);if(rall(s,b,h.slen))_exit(1);b[h.slen]=0;
  char*path=b,*cwd=b+strlen(b)+1,*p=cwd+strlen(cwd)+1;char**av=calloc(h.argc+1,8),**ev=calloc(h.envc+1,8);for(unsigned i=0;i<h.argc;i++){av[i]=p;p+=strlen(p)+1;}for(unsigned i=0;i<h.envc;i++){ev[i]=p;p+=strlen(p)+1;}
  int in[2]={-1,-1},o1[2]={-1,-1},o2[2]={-1,-1},m=-1,sl=-1;
  if(h.tty[0]||h.tty[1]||h.tty[2]){m=posix_openpt(O_RDWR|O_NOCTTY|O_CLOEXEC);grantpt(m);unlockpt(m);char pn[64];ptsname_r(m,pn,64);sl=open(pn,O_RDWR|O_NOCTTY|O_CLOEXEC);tcsetattr(sl,TCSANOW,&h.tio);ioctl(sl,TIOCSWINSZ,&h.ws);fchown(sl,h.uid,h.gid);}
  if(!h.tty[0])pipe2(in,O_CLOEXEC);if(!h.tty[1])pipe2(o1,O_CLOEXEC);if(!h.tty[2]&&!(h.same12&&!h.tty[1]))pipe2(o2,O_CLOEXEC);
  signal(SIGCHLD,SIG_DFL);signal(SIGPIPE,SIG_IGN);
  pid_t c=fork();
  if(c<0){char e[200];int n=snprintf(e,200,"cannot start process: %s\n",strerror(errno));frame(s,'2',e,n);int32_t st=126<<8;frame(s,'x',&st,4);_exit(0);}
  if(c==0){setsid();if(sl>=0)ioctl(sl,TIOCSCTTY,0);
    int f0=h.tty[0]?sl:in[0],f1=h.tty[1]?sl:o1[1],f2=h.tty[2]?sl:(o2[1]>=0?o2[1]:o1[1]);
    f0=fcntl(f0,F_DUPFD_CLOEXEC,10);f1=fcntl(f1,F_DUPFD_CLOEXEC,10);f2=fcntl(f2,F_DUPFD_CLOEXEC,10);dup2(f0,0);dup2(f1,1);dup2(f2,2);for(int i=0;i<3;i++)if(h.shut[i])close(i);
    for(int g=1;g<32;g++)if(g!=SIGKILL&&g!=SIGSTOP)signal(g,h.ign>>g&1?SIG_IGN:SIG_DFL);sigset_t u;sigemptyset(&u);sigprocmask(SIG_SETMASK,&u,0);
    umask(h.umask);setgroups(0,0);if(setresgid(h.gid,h.gid,h.gid)||setresuid(h.uid,h.uid,h.uid))_exit(126);
    if(chdir(cwd)){dprintf(2,"%s: %s\n",cwd,strerror(errno));_exit(126);}
    execve(path,av,ev);dprintf(2,"%s: %s\n",path,strerror(errno));_exit(errno==ENOENT?127:126);}
  if(strcmp(path,"/usr/bin/true"))printf("started %s %.60s\n",path,h.argc>1?av[1]:"");
  if(sl>=0)close(sl);if(in[0]>=0)close(in[0]);if(o1[1]>=0)close(o1[1]);if(o2[1]>=0)close(o2[1]);
  int wi=m>=0&&h.tty[0]?m:in[1];if(wi>=0&&wi!=m)fcntl(wi,F_SETFL,O_NONBLOCK);
  int r1=h.tty[1]?m:o1[0],r2=h.tty[2]?(h.tty[1]?-1:m):o2[0];if(m>=0&&!h.tty[1]&&!h.tty[2])r1=r1; // tty on stdin only: output goes to pipes
  int ended=syscall(SYS_pidfd_open,c,0);
  static char q[CREDIT];int qh=0,qn=0,eof=0,exited=0;static char d[65536];char t;uint32_t l;int32_t st=0;
  #define DROP do{kill(-c,SIGKILL);_exit(0);}while(0)
  for(;;){struct pollfd f[5]={{s,POLLIN,0},{r1,POLLIN,0},{r2,POLLIN,0},{qn?wi:-1,POLLOUT,0},{exited?-1:ended,POLLIN,0}};int r=poll(f,5,exited?100:20);
    if(r>0&&f[0].revents){if(rframe(s,&t,d,&l))DROP;
      if(t=='0'){if(wi>=0){memcpy(q+qh+qn,d,l);qn+=l;}else{int32_t x=l;frame(s,'k',&x,4);}}
      else if(t=='e')eof=1;else if(t=='S'){int32_t g;memcpy(&g,d,4);kill(-c,g);}
      else if(t=='W'){if(m>=0)ioctl(m,TIOCSWINSZ,d);}
      else if(t=='c'){if(d[0]=='1'&&r1>=0){close(r1);r1=-1;}if(d[0]=='2'&&r2>=0){close(r2);r2=-1;}}}
    if(qn&&wi>=0){ssize_t k=write(wi,q+qh,qn);if(k>0){qh+=k;qn-=k;if(!qn){int32_t x=qh;qh=0;frame(s,'k',&x,4);}}else if(k<0&&errno!=EAGAIN&&errno!=EINTR){if(wi!=m)close(wi);wi=-1;qn=qh=0;frame(s,'i',0,0);}}
    if(eof&&!qn&&wi>=0&&wi!=m){close(wi);wi=-1;}
    for(int i=0;i<2;i++){int*fd=i?&r2:&r1;if(*fd>=0&&f[1+i].revents){ssize_t k=read(*fd,d,sizeof d);if(k>0){if(frame(s,'1'+i,d,k))DROP;}else if(k==0||(errno!=EINTR&&errno!=EAGAIN)){close(*fd);*fd=-1;char w='1'+i;frame(s,'c',&w,1);if(!i&&h.same12){w='2';frame(s,'c',&w,1);}}}}
    if(!exited){int w=waitpid(c,&st,WNOHANG);if(w==c){exited=1;
        // flush what the program itself wrote before reporting its exit
        for(int i=0;i<2;i++){int*fd=i?&r2:&r1;struct pollfd z={*fd,POLLIN,0};while(*fd>=0&&poll(&z,1,0)>0&&(z.revents&POLLIN)){ssize_t k=read(*fd,d,sizeof d);if(k<=0)break;frame(s,'1'+i,d,k);}}
        char x[5];memcpy(x,&st,4);x[4]=!kill(-c,0)||r1>=0||r2>=0;struct pollfd z[2]={{r1,POLLIN,0},{r2,POLLIN,0}};poll(z,2,0);
        if(kill(-c,0)&&(r1<0||z[0].revents)&&(r2<0||z[1].revents))x[4]=0;frame(s,'x',x,5);if(!x[4])_exit(0);}}
    else if(r1<0&&r2<0&&kill(-c,0)){frame(s,'g',0,0);_exit(0);}
  }}
static void pump(int a,int b){static char d[65536];int ea=0,eb=0;while(!ea||!eb){struct pollfd q[2]={{ea?-1:a,POLLIN,0},{eb?-1:b,POLLIN,0}};if(poll(q,2,-1)<0)continue;if(q[0].revents){ssize_t k=read(a,d,sizeof d);if(k<=0||wall(b,d,k)){ea=1;shutdown(b,SHUT_WR);}}if(q[1].revents){ssize_t k=read(b,d,sizeof d);if(k<=0||wall(a,d,k)){eb=1;shutdown(a,SHUT_WR);}}}}
static void endinit(int g){(void)g;_exit(0);} // PID 1 ending is a real kernel panic
static int serve(void){
  setvbuf(stdout,0,_IOLBF,0);signal(SIGTERM,endinit);signal(SIGCHLD,SIG_IGN);signal(SIGPIPE,SIG_IGN);
  int s=socket(AF_VSOCK,SOCK_STREAM|SOCK_CLOEXEC,0);struct sockaddr_vm a={.svm_family=AF_VSOCK,.svm_cid=VMADDR_CID_ANY,.svm_port=7000};
  if(bind(s,(void*)&a,sizeof a)||listen(s,256)){perror("vsock");return 1;}
  for(;;){int c=accept4(s,0,0,SOCK_CLOEXEC);if(c<0)continue;
    pid_t k=fork();if(k<0)dprintf(2,"fork: %s\n",strerror(errno));if(k){close(c);continue;}
    close(s);char t;if(wall(c,"R",1)||rall(c,&t,1))_exit(0);
    if(t=='X')run_exec(c);
    if(t=='L'){char id[37];bootid(id);if(wall(c,id,36))_exit(0);while(!wall(c,".",1))usleep(100000);}
    if(t=='P')kill(1,SIGTERM);
    _exit(0);}}

/* ---------- PID 1 of the agent VM ---------- */
static int bylong(const void*a,const void*b){long x=*(long*)a,y=*(long*)b;return (x>y)-(x<y);}
static void bench(const char*what){static long us[1000];int bad=0;
  for(int i=0;i<1000;i++){struct timespec a,b;int st;clock_gettime(CLOCK_MONOTONIC,&a);
    pid_t p=fork();if(!p){int n=open("/dev/null",O_RDWR);dup2(n,0);dup2(n,1);dup2(n,2);execl("/usr/bin/true","true",NULL);_exit(127);}
    waitpid(p,&st,0);clock_gettime(CLOCK_MONOTONIC,&b);bad+=st!=0;
    us[i]=(b.tv_sec-a.tv_sec)*1000000+(b.tv_nsec-a.tv_nsec)/1000;}
  qsort(us,1000,sizeof*us,bylong);printf("BENCH %s failed=%d of 1000 median_us=%ld p95_us=%ld max_us=%ld\n",what,bad,us[500],us[950],us[999]);}
static void rule(const char*r){int f=open("/proc/sys/fs/binfmt_misc/register",O_WRONLY|O_CLOEXEC);if(write(f,r,strlen(r))<0){perror("register");_exit(1);}close(f);}
static int agent(char**av,char**env){
  setvbuf(stdout,0,_IOLBF,0);bench("native");
  int l=socket(AF_INET,SOCK_STREAM|SOCK_CLOEXEC,0),p[2],st;struct sockaddr_in a={.sin_family=AF_INET,.sin_port=htons(18923),.sin_addr.s_addr=htonl(INADDR_LOOPBACK)};
  if(bind(l,(void*)&a,sizeof a)||listen(l,64)||pipe2(p,O_CLOEXEC)){perror("agent side");return 1;}
  if(!fork()){close(p[1]);signal(SIGCHLD,SIG_IGN);signal(SIGPIPE,SIG_IGN);for(;;){int c=accept4(l,0,0,SOCK_CLOEXEC);if(c>=0&&!fork()){int d=dial(7001);if(d>=0)pump(c,d);_exit(0);}close(c);}} // the model's address
  if(!fork()){close(p[1]);char b[4096];ssize_t k;while((k=read(p[0],b,sizeof b))>0)wall(1,b,k);_exit(0);} // the agent's output, to the console
  pid_t c=fork();
  if(!c){setsid();dup2(open("/dev/null",O_RDONLY|O_CLOEXEC),0);dup2(p[1],1);dup2(p[1],2);if(chdir("/workspace")||setgroups(0,0)||setresgid(1000,1000,1000)||setresuid(1000,1000,1000)||ptrace(PTRACE_TRACEME,0,0,0))_exit(126);execve(av[0],av,env);_exit(127);}
  close(p[1]);
  // The traced agent stops once its program is loaded, before its first instruction: the rules miss it and catch all it starts.
  if(waitpid(c,&st,0)!=c||!WIFSTOPPED(st)){printf("AGENT did not start status=%d\n",st);return 1;}
  rule(":rxelf:M:0:\\x7fELF\\x00\\x00\\x00\\x00\\x00\\x00\\x00\\x00\\x00:\\xff\\xff\\xff\\xff\\x00\\x00\\x00\\x00\\x00\\x00\\x00\\x00\\xff:/rx:POF");
  rule(":rxscr:M:0:#!::/rx:POF");
  char id[37];bootid(id);printf("AGENT START pid=%d boot_id=%s\n",c,id);
  ptrace(PTRACE_DETACH,c,0,0);
  while(wait(&st)!=c);
  if(WIFSIGNALED(st))printf("AGENT EXIT signal=%d\n",WTERMSIG(st));else printf("AGENT EXIT status=%d\n",WEXITSTATUS(st));
  bench("split");for(;;)pause();}
int main(int c,char**v,char**e){if(c==2&&!strcmp(v[1],"--serve"))return serve();if(c>2&&!strcmp(v[1],"--agent"))return agent(v+2,e);return stub(c,v,e);}
