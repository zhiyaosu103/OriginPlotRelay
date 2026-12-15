//go:build ignore

#include <Origin.h>
#include <../OriginLab/okThemeID.h>

int origin_mcp_apply_graph_style()
{
    char name[MAXLINE];
    if (!LT_get_str("mcpNativeGraphName$", name, MAXLINE))
        return 0;
    GraphPage page(name);
    if (!page.IsValid())
        return 0;

    double symbol_size = 0, line_width = 0;
    LT_get_var("mcpNativeSymbolSize", &symbol_size);
    LT_get_var("mcpNativeLineWidth", &line_width);
    Tree theme;
    theme.Root.ID = OTID_ROOT;
    TreeNode global = theme.Root.AddNode("Global");
    global.ID = OTID_GLOBAL;
    if (symbol_size > 0)
    {
        TreeNode symbols = global.AddNode("SymbolSize");
        symbols.ID = OTID_GLOBAL_SYMBOL_SIZE;
        symbols.dVal = symbol_size;
    }
    if (line_width > 0)
    {
        TreeNode lines = global.AddNode("PlotLineWidth");
        lines.ID = OTID_GLOBAL_PLOT_LINE_WIDTH;
        lines.dVal = line_width;
    }
    return page.ApplyFormat(theme) ? 1 : 0;
}

string origin_mcp_graph_plot_info()
{
    char name[MAXLINE];
    if (!LT_get_str("mcpNativeGraphName$", name, MAXLINE))
        return "";
    GraphPage page(name);
    if (!page.IsValid())
        return "";
    string json = "[";
    for (int layer_index = 0; layer_index < page.Layers.Count(); layer_index++)
    {
        GraphLayer layer = page.Layers(layer_index);
        if (layer_index)
            json += ",";
        json += "[";
        for (int plot_index = 0; plot_index < layer.DataPlots.Count(); plot_index++)
        {
            DataPlot plot = layer.DataPlots(plot_index);
            if (plot_index)
                json += ",";
            string value;
            value.Format("{\"plot_type\":%d,\"coordinate_type\":%d,\"line_width_pt\":", plot.GetPlotType(), layer.GetCoordinateType());
            json += value;
            Tree style;
            style = plot.GetFormat(FPB_ALL, FOB_ALL, true, true);
            double width = -1;
            if (style.Root.Line.Width)
                width = style.Root.Line.Width.dVal;
            if (width > 0 && width <= 100)
            {
                value.Format("%g", width);
                json += value;
            }
            else
                json += "null";
            if(plot.GetPlotType()==240) {
                value.Format(",\"connect\":%d,\"drop_z\":%d,\"symbol\":%d", style.Root.Line.ConnectSymbols.nVal, style.Root.DropLines.Z.nVal,style.Root.Symbol.Shape.nVal);
                json += value;
            }
            if(plot.GetPlotType()==103) {
                value.Format(",\"flat\":%d,\"offset\":%.8g",style.Root.Flat.nVal,style.Root.ZOffset.dVal);
                json += value;
            }
            json += "}";
        }
        json += "]";
    }
    json += "]";
    return json;
}

int origin_mcp_matrix_mask()
{
    char book[MAXLINE];
    double sheet = 0;
    if (!LT_get_str("mcpNativeMatrixBook$", book, MAXLINE) || !LT_get_var("mcpNativeMatrixSheet", &sheet))
        return -1;
    MatrixPage page(book);
    if (!page.IsValid() || sheet < 1 || sheet > page.Layers.Count())
        return -1;
    MatrixLayer layer = page.Layers((int)sheet - 1);
    MatrixObject object = layer.MatrixObjects(0);
    if (!object.IsValid() || object.GetInternalDataType() != FSI_DOUBLE)
        return -1;
    matrix<double>& current = object.GetDataObject();
    int count = 0;
    for(int r = 0; r < current.GetNumRows(); ++r)
        for(int c = 0; c < current.GetNumCols(); ++c)
            if(current[r][c] < -1e150)
            {
                current[r][c] = NANUM;
                ++count;
            }
    return count;
}

int origin_mcp_matrix_missing(int index, double value)
{
    char book[MAXLINE];
    double sheet = 0;
    if (!LT_get_str("mcpNativeMatrixBook$", book, MAXLINE) || !LT_get_var("mcpNativeMatrixSheet", &sheet))
        return 0;
    MatrixPage page(book);
    if (!page.IsValid() || sheet < 1 || sheet > page.Layers.Count())
        return 0;
    MatrixLayer layer = page.Layers((int)sheet - 1);
    MatrixObject object = layer.MatrixObjects(index);
    if (!object.IsValid())
        return 0;
    return layer.SetMissingValue(FSI_DOUBLE, &value, index, index) == 0 ? 1 : 0;
}

string origin_mcp_clone_csv()
{
    char book[MAXLINE];
    double count = 0, sheet_index = 0;
    if (!LT_get_str("mcpNativeCloneBook$", book, MAXLINE) || !LT_get_var("mcpNativeCloneCount", &count) ||
        !LT_get_var("mcpNativeCloneSheet", &sheet_index) || count < 1 || count > 4)
        return "";
    WorksheetPage page(book);
    if (!page.IsValid() || sheet_index < 1 || sheet_index > page.Layers.Count())
        return "";

    string output;
    for (int index = 1; index <= (int)count; index++)
    {
        string key;
        key.Format("mcpNativeCloneSource%d$", index);
        char source[MAXFULLPATH];
        if (!LT_get_str(key, source, MAXFULLPATH))
            return output;
        DWORD flags = DW_COPY_WORKBOOK | DW_COPY_DATA | DW_COPY_IN_OPERATIONS | DW_COPY_OUT_OPERATIONS |
                      DW_KEEP_ACTIVE | DW_VISIBILITY_HIDDEN | DW_NO_SET_LONG_NAME | DW_UNDOABLE;
        Page clone = page.Clone(flags);
        if (!clone.IsValid())
            return output;
        Datasheet target = clone.Layers((int)sheet_index - 1);
        if (!target.IsValid())
            return output;
        target.SetProp("DC.Source", source, -1, OCSetPropInfoBit_CONN_NO_REMOVE_SAVED_IMPORT_CHANGES);
        target.DoMethod("DC.Import", ODEGENERICMSG_IMPORT_FROM_CLONE_IMPORT);
        if (target.GetProp("DC.SStatus") != SSTATUS_NOT_DIRTY)
            return output;
        if (index > 1)
            output += ",";
        string name;
        clone.GetName(name);
        output += name;
    }
    return output;
}




string origin_mcp_source(int index, int curve)
{
    char name[MAXLINE];
    if (!LT_get_str("mcpNativeGraphName$", name, MAXLINE))
        return "";
    GraphPage page(name);
    if (!page.IsValid())
        return "";
    GraphLayer layer = page.Layers(index);
    if (!layer.IsValid())
        return "";
    DataPlot plot = layer.DataPlots(curve);
    string source;
    if (plot.IsValid())
        plot.GetRangeString(source, NTYPE_BOOKSHEET_XY_RANGE);
    return source;
}

// Pseudo-Voigt groups share widths within a doublet. The satellite has
// fixed displacement and relative height, so its area ratio is fixed too.
static double mcp_peak(double x, vector& p, vector& cfg, int groups, double eta)
{
    double y = 0;
    for(int i=0; i<groups; ++i) {
        int k = 3*i;
        for(int j=0; j<2; ++j) {
            double h = j ? cfg[4*i+3] : 1.0;
            if(h==0) continue;
            double t = 2*(x-p[k]-j*cfg[4*i+2])/p[k+1];
            y += h*p[k+2]*(eta/(1+t*t)+(1-eta)*exp(-0.6931471805599453*t*t));
        }
    }
    return y;
}

string origin_mcp_peak_groups(int cx, int cy, int groups, double eta)
{
    Worksheet w = Project.ActiveLayer();
    if (!w.IsValid() || groups<1 || groups>6 || cx<0 || cy<0 || cx>=w.GetNumCols() || cy>=w.GetNumCols())
        return "";
    Dataset xx(w,cx), yy(w,cy);
    int n=xx.GetSize(), d=3*groups;
    if(n<24 || n>8192 || n!=yy.GetSize()) return "";
    vector cfg(24), p(18), bg(n), cum(n), trial(18), jac(18), mat(342);
    int i,j,k,r;
    for(i=0;i<groups*4;i++) {
        string key;
        key.Format("mcpSeed%d",i);
        double v=0;
        if(!LT_get_var(key,&v)) return "";
        cfg[i]=v;
    }
    double left=0,right=0;
    for(i=0;i<12;i++) {left+=yy[i]/12.;right+=yy[n-i-1]/12.;}
    for(i=0;i<n;i++) bg[i]=left+(right-left)*i/(n-1.);
    for(j=0;j<15;j++) {
        cum[0]=0;
        for(i=1;i<n;i++) {
            double a=yy[i-1]-bg[i-1],b=yy[i]-bg[i];
            cum[i]=cum[i-1]+((a>0?a:0)+(b>0?b:0))*(xx[i]-xx[i-1])/2;
        }
        if(cum[n-1]<=0) return "";
        for(i=0;i<n;i++) bg[i]=left+(right-left)*cum[i]/cum[n-1];
    }
    for(j=0;j<groups;j++) {
        p[j*3]=cfg[4*j]; p[j*3+1]=cfg[4*j+1];
        int nearIndex=0;
        for(i=1;i<n;i++) if(fabs(xx[i]-p[j*3])<fabs(xx[nearIndex]-p[j*3])) nearIndex=i;
        p[j*3+2]=yy[nearIndex]-bg[nearIndex];
        if(p[j*3+2]<=0) return "";
    }
    // Damped least squares, pivoted normal equations, bounded iteration count.
    double lambda=0.001;
    int stride=d+1;
    for(int it=0;it<60;it++) {
        for(i=0;i<d*stride;i++) mat[i]=0;
        double cost=0;
        for(i=0;i<n;i++) {
            double y=mcp_peak(xx[i],p,cfg,groups,eta);
            double diff=yy[i]-bg[i]-y;
            cost+=diff*diff;
            for(j=0;j<d;j++) {
                double orig=p[j],h=1e-6*(1+fabs(orig));
                p[j]=orig+h;
                jac[j]=(mcp_peak(xx[i],p,cfg,groups,eta)-y)/h;
                p[j]=orig;
            }
            for(j=0;j<d;j++) {
                for(k=0;k<d;k++) mat[j*stride+k]+=jac[j]*jac[k];
                mat[j*stride+d]+=jac[j]*diff;
            }
        }
        for(j=0;j<d;j++) mat[j*stride+j]*=(1+lambda);
        for(j=0;j<d;j++) {
            int pivot=j;
            for(k=j+1;k<d;k++) if(fabs(mat[k*stride+j])>fabs(mat[pivot*stride+j])) pivot=k;
            for(k=j;k<=d;k++) {
                double temp=mat[j*stride+k];
                mat[j*stride+k]=mat[pivot*stride+k]; mat[pivot*stride+k]=temp;
            }
            double diag=mat[j*stride+j];
            if(fabs(diag)<1e-20) return "";
            for(k=j;k<=d;k++) mat[j*stride+k]/=diag;
            for(r=0;r<d;r++) if(r!=j) {
                double mult=mat[r*stride+j];
                for(k=j;k<=d;k++) mat[r*stride+k]-=mult*mat[j*stride+k];
            }
        }
        bool valid=true;
        for(j=0;j<d;j++) {
            trial[j]=p[j]+mat[j*stride+d];
            if(j%3==0 ? (trial[j]<xx[0] || trial[j]>xx[n-1]) : trial[j]<=0) valid=false;
        }
        double nextCost=0;
        if(valid) for(i=0;i<n;i++) {
            double e=yy[i]-bg[i]-mcp_peak(xx[i],trial,cfg,groups,eta);
            nextCost+=e*e;
        }
        if(!valid || nextCost>cost) {lambda*=10;continue;}
        for(j=0;j<d;j++) p[j]=trial[j];
        if(cost-nextCost<1e-9*(1+cost)) {
            string result;
            result.Format("[%d,%.15g,%.15g,%.15g",it+1,left,right,nextCost);
            for(j=0;j<d;j++) {
                string item;
                item.Format(",%.15g",p[j]); result+=item;
            }
            result+="]";
            return result;
        }
        lambda*=0.3;
    }
    return "";
}

int origin_mcp_format_track(int index, int mode, int color)
{
    GraphLayer gl=Project.ActiveLayer();
    if(!gl.IsValid() || index<0 || index>=gl.DataPlots.Count()) return 0;
    DataPlot dp=gl.DataPlots(index);
    if(!dp.IsValid()) return 0;
    Tree tr;
    if(mode==0 || mode==1) {
        tr.Root.Fill.ColorType.nVal=2;
        if(mode==1) {
            tr.Root.Flat.nVal=1;
            tr.Root.ZOffset.dVal=0.0;
        }
        tr.Root.Fill.EnableBackColor.nVal=0;
        tr.Root.Grids.Width.dVal=0.05;
        tr.Root.Transparency.nVal=mode ? 0 : 45;
        tr.Root.ColorMap.FlipPal.nVal=1;
    } else {
        tr.Root.DropLines.Z.nVal=0;
        tr.Root.Line.ConnectSymbols.nVal=mode==2 ? 1 : 0;
        tr.Root.Line.Color.nVal=color;
        tr.Root.Line.Width.dVal=3.0;
        tr.Root.Line.Style.nVal=0;
        tr.Root.Symbol.Size.dVal=mode==2 ? 0.0 : (mode==3 ? 12.0 : 16.0);
        if(mode>2) {
            tr.Root.Symbol.Symbol2DEnable.nVal=1;
            tr.Root.Symbol.Shape.nVal=mode==3 ? 2 : 9;
            tr.Root.Symbol.EdgeColor.nVal=color;
            tr.Root.Symbol.FillColor.nVal=color;
            tr.Root.Symbol.Interior.nVal=mode==3 ? 3 : 1;
        }
    }
    dp.UpdateThemeIDs(tr.Root);
    dp.ApplyFormat(tr,true,true);
    return 1;
}

// Export a copy without rebinding File > Save to the export destination.
int origin_mcp_project_copy()
{
    char path[MAXLINE];
    if (!LT_get_str("mcpProjectCopyPath$", path, MAXLINE))
        return 0;
    return Project.Save(path, false) ? 1 : 0;
}

int origin_mcp_modified()
{
    return Project.IsModified() ? 1 : 0;
}

string origin_mcp_project_path()
{
    return Project.GetPath() + Project.GetName(true);
}

int origin_mcp_api_version() { return 11; }
