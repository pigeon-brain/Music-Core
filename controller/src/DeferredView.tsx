import {Component, lazy, Suspense, type ComponentType, type LazyExoticComponent} from 'react';

type Loader<P> = () => Promise<{default:ComponentType<P>}>;
type Props<P> = {load:Loader<P>; initial:LazyExoticComponent<ComponentType<P>>; viewProps:P};

// Keep loading/error boundaries inside the view. A missing optional chunk must
// never unmount the shared audio element, footer, or connection controller.
class ViewBoundary<P extends object> extends Component<Props<P>, {failed:boolean}> {
  state = {failed:false};
  View = this.props.initial;
  static getDerivedStateFromError() { return {failed:true}; }
  retry = () => { this.View=lazy(this.props.load); this.setState({failed:false}); };
  render() {
    if (this.state.failed) return <div role="alert"><p>화면을 불러오지 못했습니다.</p><button onClick={this.retry}>다시 시도</button></div>;
    const View=this.View;
    return <Suspense fallback={<p role="status">화면을 불러오는 중…</p>}><View {...this.props.viewProps}/></Suspense>;
  }
}

export function deferredView<P extends object>(load:Loader<P>) {
  const initial=lazy(load);
  return function DeferredView(props:P) { return <ViewBoundary load={load} initial={initial} viewProps={props}/>; };
}
