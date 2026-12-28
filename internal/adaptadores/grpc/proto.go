package grpcapi

import (
	"github.com/google/uuid"

	pb "github.com/sygns13/sisventas-v2-catalogo/internal/adaptadores/grpc/pb/sv/catalogo/v1"
	"github.com/sygns13/sisventas-v2-catalogo/internal/aplicacion"
)

// aProto convierte la vista del producto (la misma del data de los eventos)
// al mensaje del contrato.
func aProto(v aplicacion.ProductoVista) *pb.Producto {
	out := &pb.Producto{
		Id: v.ID.String(), Codigo: v.Codigo, Nombre: v.Nombre, Descripcion: v.Descripcion, TipoItem: tipoItem(v.TipoItem),
		CategoriaId: v.CategoriaID.String(), MarcaId: idOpcional(v.MarcaID), PresentacionId: idOpcional(v.PresentacionID),
		AfectacionIgv: v.AfectacionIgv, CodigoTasa: v.CodigoTasa, Icbper: v.Icbper, CodigoProductoSunat: v.CodigoProductoSunat,
		ControlaLotes: v.ControlaLotes, StockMinimo: v.StockMinimo, Ubicacion: v.Ubicacion, Activo: v.Activo,
		Version:  int32(v.Version), //nolint:gosec // G115: versión pequeña
		Unidades: make([]*pb.ProductoUnidad, 0, len(v.Unidades)),
	}
	if v.Isc != nil {
		out.Isc = &pb.Isc{Sistema: v.Isc.Sistema, PrecioSugerido: v.Isc.PrecioSugerido}
		switch {
		case v.Isc.Tasa != nil:
			out.Isc.Valor = &pb.Isc_Tasa{Tasa: *v.Isc.Tasa}
		case v.Isc.Monto != nil:
			out.Isc.Valor = &pb.Isc_Monto{Monto: *v.Isc.Monto}
		}
	}
	for _, u := range v.Unidades {
		out.Unidades = append(out.Unidades, &pb.ProductoUnidad{
			Id: u.ID.String(), UnidadMedidaId: u.UnidadMedidaID.String(), Nombre: u.Nombre, Abreviatura: u.Abreviatura,
			CodigoUnidadSunat: u.CodigoUnidadSunat, Factor: u.Factor, EsBase: u.EsBase, CodigoBarras: u.CodigoBarras, Activo: u.Activo,
		})
	}
	return out
}

func idOpcional(id *uuid.UUID) *string {
	if id == nil {
		return nil
	}
	return new(id.String())
}

func tipoItem(s string) pb.TipoItem {
	switch s {
	case "BIEN":
		return pb.TipoItem_TIPO_ITEM_BIEN
	case "SERVICIO":
		return pb.TipoItem_TIPO_ITEM_SERVICIO
	}
	return pb.TipoItem_TIPO_ITEM_UNSPECIFIED
}
