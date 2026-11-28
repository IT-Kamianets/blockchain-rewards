package keeper

import (
	"context"
	"errors"

	"cosmossdk.io/collections"
	"github.com/cosmos/cosmos-sdk/types/query"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/IT-Kamianets/blockchain-rewards/x/rewards/types"
)

type queryServer struct{ k Keeper }

// NewQueryServerImpl returns the query service of the module.
func NewQueryServerImpl(k Keeper) types.QueryServer { return queryServer{k: k} }

var _ types.QueryServer = queryServer{}

func (q queryServer) Params(ctx context.Context, req *types.QueryParamsRequest) (*types.QueryParamsResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "invalid request")
	}
	p, err := q.k.Params.Get(ctx)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return &types.QueryParamsResponse{Params: p}, nil
}

func (q queryServer) Program(ctx context.Context, req *types.QueryProgramRequest) (*types.QueryProgramResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "invalid request")
	}
	p, err := q.k.Programs.Get(ctx, req.Id)
	if errors.Is(err, collections.ErrNotFound) {
		return nil, status.Errorf(codes.NotFound, "program %d not found", req.Id)
	}
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return &types.QueryProgramResponse{Program: p}, nil
}

func (q queryServer) Programs(ctx context.Context, req *types.QueryProgramsRequest) (*types.QueryProgramsResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "invalid request")
	}
	ps, page, err := query.CollectionPaginate(ctx, q.k.Programs, req.Pagination,
		func(_ uint64, p types.Program) (types.Program, error) { return p, nil })
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return &types.QueryProgramsResponse{Programs: ps, Pagination: page}, nil
}

func (q queryServer) Weights(ctx context.Context, req *types.QueryWeightsRequest) (*types.QueryWeightsResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "invalid request")
	}
	if _, err := q.k.GetProgram(ctx, req.ProgramId); err != nil {
		return nil, status.Errorf(codes.NotFound, "program %d not found", req.ProgramId)
	}
	ws, page, err := query.CollectionPaginate(ctx, q.k.Weights, req.Pagination,
		func(key collections.Pair[uint64, string], w uint64) (types.Weight, error) {
			return types.Weight{Address: key.K2(), Weight: w}, nil
		},
		query.WithCollectionPaginationPairPrefix[uint64, string](req.ProgramId))
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return &types.QueryWeightsResponse{Weights: ws, Pagination: page}, nil
}
